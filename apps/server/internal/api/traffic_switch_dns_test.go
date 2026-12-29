package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A DNS server that behaves like the ones a disaster day produces. Every knob
// here is a way a real server has failed somebody: it accepted the update and
// changed nothing, it refused because the key is not allowed to touch that
// zone, it answered about another name, it signed with a key that is not the
// one shared with it, it went quiet, or it lost power in the middle of the
// exchange.
//
// This file and traffic_switch_dns.go are the only two that import
// github.com/miekg/dns. The fake needs it for the same reason the server does:
// building and signing wire-format DNS by hand in a test would prove only that
// the test and the server share one misreading of the RFC.

// fakeTSIG is the key a fake shares with the server under test, in the form the
// credential directory holds.
const (
	fakeTSIGName   = "kloudview-update."
	fakeTSIGSecret = "c2VjcmV0LWtleS1mb3ItdGhlLXRlc3Qtb25seQ=="
	// fakeOtherSecret is a different key, for a server that signs its answer
	// with something other than what it was given.
	fakeOtherSecret = "YW5vdGhlci1rZXktdGhhdC1pcy1ub3QtdGhlLW9uZQ=="
)

// fakeDNS is a DNS server a test owns, answering on one port over UDP and TCP.
type fakeDNS struct {
	t    *testing.T
	Addr string

	mu sync.Mutex
	// values is what each name answers with, by name and type.
	values map[string][]string
	// ttls is the TTL each name carries.
	ttls map[string]int
	// updates counts every UPDATE that arrived. The whole restart story turns
	// on this never going past one.
	updates int
	// queries counts every question asked.
	queries int

	// apply is whether an UPDATE changes what this server answers with. False
	// is the lie: it accepts and changes nothing.
	apply bool
	// rcode is what it answers an UPDATE with.
	rcode int
	// badMAC makes it sign its answers with a key nobody shares with it.
	badMAC bool
	// delay is how long it waits before answering.
	delay time.Duration
	// silent makes it take the message and never answer, which over TCP is a
	// connection closed mid-exchange and over UDP is a silence. The message is
	// read and applied first, because that is the case that matters: a server
	// that carried the update out and then lost the answer is
	// indistinguishable, from here, from one that never saw it.
	silent bool
	// answerAbout makes every answer be about this name instead of the one
	// that was asked for.
	answerAbout string
	// onUpdate is called the moment an UPDATE arrives, before it is applied, so
	// a test can look at what this server had written down at that instant.
	onUpdate func()

	servers []*dns.Server
}

// startFakeDNS serves zone with the records given, as "name|TYPE" to a value.
func startFakeDNS(t *testing.T, records map[string]string, ttl int) *fakeDNS {
	t.Helper()
	fake := &fakeDNS{t: t, values: map[string][]string{}, ttls: map[string]int{}, apply: true, rcode: dns.RcodeSuccess}
	for key, value := range records {
		name, recordType, _ := strings.Cut(key, "|")
		fake.values[fakeKey(name, recordType)] = []string{value}
		fake.ttls[fakeKey(name, recordType)] = ttl
	}
	packet, listener := listenOnOnePort(t)
	fake.Addr = listener.Addr().String()
	provider := fakeTsigProvider{fake: fake}
	for _, server := range []*dns.Server{
		{PacketConn: packet, Handler: dns.HandlerFunc(fake.serve), TsigProvider: provider},
		{Listener: listener, Handler: dns.HandlerFunc(fake.serve), TsigProvider: provider},
	} {
		// A real DNS server that takes updates accepts the UPDATE opcode. The
		// library's default refuses it with NOTIMP, which would make every
		// test below pass for the wrong reason.
		server.MsgAcceptFunc = func(dns.Header) dns.MsgAcceptAction { return dns.MsgAccept }
		started := make(chan struct{})
		server.NotifyStartedFunc = func() { close(started) }
		fake.servers = append(fake.servers, server)
		go func(s *dns.Server) { _ = s.ActivateAndServe() }(server)
		<-started
	}
	t.Cleanup(fake.stop)
	return fake
}

// fakeKey names one record. The name is compared without case, as DNS compares
// names; the type is not, because "a" is not a record type.
func fakeKey(name, recordType string) string {
	return strings.ToLower(dns.Fqdn(name)) + "|" + strings.ToUpper(recordType)
}

// stop closes the listeners, which is a server that has lost power: the next
// exchange is refused rather than answered or waited for.
func (f *fakeDNS) stop() {
	for _, server := range f.servers {
		_ = server.Shutdown()
	}
}

// listenOnOnePort gives a UDP and a TCP listener on the same port, so one
// address serves both an update and a question.
func listenOnOnePort(t *testing.T) (net.PacketConn, net.Listener) {
	t.Helper()
	for attempt := 0; attempt < 32; attempt++ {
		packet, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			continue
		}
		port := packet.LocalAddr().(*net.UDPAddr).Port
		listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			return packet, listener
		}
		_ = packet.Close()
	}
	t.Fatal("no port was free for both UDP and TCP")
	return nil, nil
}

func (f *fakeDNS) set(name, recordType, value string, ttl int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.values[fakeKey(name, recordType)] = []string{value}
	f.ttls[fakeKey(name, recordType)] = ttl
}

func (f *fakeDNS) answers(name, recordType string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.values[fakeKey(name, recordType)]...)
}

func (f *fakeDNS) updateCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.updates
}

func (f *fakeDNS) serve(w dns.ResponseWriter, request *dns.Msg) {
	f.mu.Lock()
	delay, silent, rcode, apply, about := f.delay, f.silent, f.rcode, f.apply, f.answerAbout
	f.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	reply := new(dns.Msg)
	reply.SetReply(request)
	if request.Opcode == dns.OpcodeUpdate {
		f.mu.Lock()
		if f.onUpdate != nil {
			f.onUpdate()
		}
		f.updates++
		if apply {
			for _, resource := range request.Ns {
				key := fakeKey(resource.Header().Name, dns.TypeToString[resource.Header().Rrtype])
				switch typed := resource.(type) {
				case *dns.A:
					f.values[key] = []string{typed.A.String()}
					f.ttls[key] = int(typed.Hdr.Ttl)
				case *dns.AAAA:
					f.values[key] = []string{typed.AAAA.String()}
					f.ttls[key] = int(typed.Hdr.Ttl)
				}
			}
		}
		f.mu.Unlock()
		reply.Rcode = rcode
	} else if len(request.Question) == 1 {
		f.mu.Lock()
		f.queries++
		question := request.Question[0]
		name := question.Name
		if about != "" {
			name = dns.Fqdn(about)
			reply.Question = []dns.Question{{Name: name, Qtype: question.Qtype, Qclass: question.Qclass}}
		}
		key := fakeKey(name, dns.TypeToString[question.Qtype])
		for _, value := range f.values[key] {
			header := dns.RR_Header{Name: name, Rrtype: question.Qtype, Class: dns.ClassINET, Ttl: uint32(f.ttls[key])}
			if question.Qtype == dns.TypeAAAA {
				reply.Answer = append(reply.Answer, &dns.AAAA{Hdr: header, AAAA: net.ParseIP(value)})
			} else {
				reply.Answer = append(reply.Answer, &dns.A{Hdr: header, A: net.ParseIP(value)})
			}
		}
		if len(reply.Answer) == 0 {
			reply.Rcode = dns.RcodeNameError
		}
		f.mu.Unlock()
	}
	if silent {
		// Taken, acted on, and never answered. Over TCP the connection closes
		// under the client; over UDP nothing comes back at all.
		_ = w.Close()
		return
	}
	if request.IsTsig() != nil {
		reply.SetTsig(fakeTSIGName, dns.HmacSHA256, 300, time.Now().Unix())
	}
	_ = w.WriteMsg(reply)
}

// fakeTsigProvider verifies with the key it was given and signs with whatever
// the fake's badMAC knob says, so a test can hand this server a correctly
// signed request and get back an answer signed by somebody else.
type fakeTsigProvider struct{ fake *fakeDNS }

func (p fakeTsigProvider) Generate(message []byte, rr *dns.TSIG) ([]byte, error) {
	p.fake.mu.Lock()
	bad := p.fake.badMAC
	p.fake.mu.Unlock()
	secret := fakeTSIGSecret
	if bad {
		secret = fakeOtherSecret
	}
	return tsigMAC(secret, rr.Algorithm, message)
}

func (p fakeTsigProvider) Verify(message []byte, rr *dns.TSIG) error {
	want, err := tsigMAC(fakeTSIGSecret, rr.Algorithm, message)
	if err != nil {
		return err
	}
	got, err := hex.DecodeString(rr.MAC)
	if err != nil || !hmac.Equal(want, got) {
		return dns.ErrSig
	}
	return nil
}

func tsigMAC(secret, algorithm string, message []byte) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(secret)
	if err != nil {
		return nil, err
	}
	var digest hash.Hash
	switch dns.CanonicalName(algorithm) {
	case dns.HmacSHA256:
		digest = hmac.New(sha256.New, raw)
	case dns.HmacSHA512:
		digest = hmac.New(sha512.New, raw)
	default:
		return nil, dns.ErrKeyAlg
	}
	digest.Write(message)
	return digest.Sum(nil), nil
}

// ---- what the exchange itself does ----

// testExchange is the real DNS code, reaching only the loopback a test's own
// fake listens on.
func testExchange(timeout time.Duration) miekgExchange {
	return miekgExchange{guard: loopbackGuard(), timeout: timeout}
}

func testPlan(fake *fakeDNS, resolvers ...string) domain.TrafficDNSPlan {
	if len(resolvers) == 0 {
		resolvers = []string{fake.Addr}
	}
	return domain.TrafficDNSPlan{
		Server: fake.Addr, Zone: "example.com.",
		Records:   []domain.TrafficRecord{{Name: "core.example.com.", Type: domain.TrafficRecordA, Value: "203.0.113.10", TTL: 30}},
		TSIGRef:   "tsig-core",
		Resolvers: resolvers,
	}
}

func testKey() tsigKey {
	return tsigKey{Algorithm: dns.HmacSHA256, Name: fakeTSIGName, Secret: fakeTSIGSecret}
}

// The plain case, which also proves the signing is right: a server that could
// not verify the TSIG would refuse with NOTAUTH rather than apply anything.
func TestASignedUpdateIsAcceptedAndChangesWhatTheNameAnswersWith(t *testing.T) {
	fake := startFakeDNS(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 30)
	answer, err := testExchange(2*time.Second).update(context.Background(), fake.Addr, testPlan(fake), testKey())
	if err != nil {
		t.Fatalf("the update failed: %v", err)
	}
	if !answer.Accepted || answer.Rcode != "NOERROR" {
		t.Fatalf("answer = %+v", answer)
	}
	if got := fake.answers("core.example.com.", "A"); len(got) != 1 || got[0] != "203.0.113.10" {
		t.Fatalf("the server answers with %v, want 203.0.113.10", got)
	}
}

// A server that refuses says which refusal it is, because REFUSED and NOTAUTH
// send an operator to two different places: the zone's allow-update rule, and
// the key. NOTAUTH arrives as an error rather than as a code, because the
// library will not verify the signature on an answer from a server that says
// it does not accept the key, and it is reported as the code all the same.
func TestARefusedUpdateIsReportedWithTheCodeTheServerGave(t *testing.T) {
	for _, row := range []struct {
		rcode   int
		name    string
		asError bool
	}{
		{dns.RcodeRefused, "REFUSED", false},
		{dns.RcodeNotAuth, "NOTAUTH", true},
	} {
		fake := startFakeDNS(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 30)
		fake.rcode, fake.apply = row.rcode, false
		answer, err := testExchange(2*time.Second).update(context.Background(), fake.Addr, testPlan(fake), testKey())
		if (err != nil) != row.asError {
			t.Fatalf("%s: err = %v", row.name, err)
		}
		if answer.Accepted || answer.Rcode != row.name {
			t.Fatalf("answer = %+v, want %s and not accepted", answer, row.name)
		}
		if got := fake.answers("core.example.com.", "A"); got[0] != "192.0.2.5" {
			t.Fatalf("a refused update changed the record to %v", got)
		}
	}
}

// An answer signed with a key that is not the one shared with this server is
// not an answer: the refusal says the answer did not come from the server the
// key is shared with, which is what a wrong MAC actually means.
func TestAnAnswerSignedWithTheWrongKeyIsRefused(t *testing.T) {
	fake := startFakeDNS(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 30)
	fake.badMAC = true
	_, err := testExchange(2*time.Second).update(context.Background(), fake.Addr, testPlan(fake), testKey())
	if err == nil {
		t.Fatal("an answer with a bad TSIG MAC was accepted")
	}
	if !strings.Contains(err.Error(), "TSIG") {
		t.Fatalf("refusal = %q, which does not say the signature was wrong", err)
	}
	if strings.Contains(err.Error(), fakeTSIGSecret) || strings.Contains(err.Error(), fakeOtherSecret) {
		t.Fatalf("the refusal carries a key: %q", err)
	}
}

// A server that hangs past the timeout is a failed update, not a successful
// one, and not a wait that never ends.
func TestAnUpdateToAServerThatHangsFailsWhenTheTimeoutPasses(t *testing.T) {
	fake := startFakeDNS(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 30)
	fake.silent = true
	started := time.Now()
	_, err := testExchange(300*time.Millisecond).update(context.Background(), fake.Addr, testPlan(fake), testKey())
	if err == nil {
		t.Fatal("a server that never answered reported a successful update")
	}
	if waited := time.Since(started); waited > 5*time.Second {
		t.Fatalf("the exchange waited %s, past its own timeout", waited)
	}
}

// A slow server is still a server. An answer inside the timeout is read, not
// discarded.
func TestAnUpdateThatIsAnsweredLateIsStillAnAnswer(t *testing.T) {
	fake := startFakeDNS(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 30)
	fake.delay = 250 * time.Millisecond
	answer, err := testExchange(3*time.Second).update(context.Background(), fake.Addr, testPlan(fake), testKey())
	if err != nil || !answer.Accepted {
		t.Fatalf("answer = %+v, err = %v", answer, err)
	}
}

// A server that has lost power does not answer and is not waited for: the
// connection is refused, which is the quickest honest failure there is.
func TestAnUpdateToAServerThatDiedIsRefusedRatherThanWaitedFor(t *testing.T) {
	fake := startFakeDNS(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 30)
	plan := testPlan(fake)
	fake.stop()
	_, err := testExchange(3*time.Second).update(context.Background(), fake.Addr, plan, testKey())
	if err == nil {
		t.Fatal("a server that is not there answered an update")
	}
}

// A resolver answering about another name is answering a question nobody
// asked. Believing it would let one misdirected answer read as a switch that
// worked.
func TestAResolverThatAnswersAboutAnotherNameIsNotBelieved(t *testing.T) {
	fake := startFakeDNS(t, map[string]string{"other.example.com.|A": "203.0.113.10"}, 30)
	fake.answerAbout = "other.example.com."
	_, err := testExchange(2*time.Second).lookup(context.Background(), fake.Addr, "core.example.com.", domain.TrafficRecordA)
	if err == nil {
		t.Fatal("an answer about another name was read as this name's")
	}
	if !strings.Contains(err.Error(), "other.example.com") {
		t.Fatalf("refusal = %q, which does not name what was answered about", err)
	}
}

// The TTL a lookup reads is the record's own, because it is the only input to
// how long clients may keep the old address.
func TestALookupReadsTheRecordsTTL(t *testing.T) {
	fake := startFakeDNS(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 120)
	answer, err := testExchange(2*time.Second).lookup(context.Background(), fake.Addr, "core.example.com.", domain.TrafficRecordA)
	if err != nil {
		t.Fatal(err)
	}
	if !answer.Found || answer.TTL != 120 || len(answer.Values) != 1 || answer.Values[0] != "192.0.2.5" {
		t.Fatalf("answer = %+v", answer)
	}
}

// A name nothing answers for is not an error. It is a name with no old TTL, and
// the difference matters: an error would hide a switch, and a wrong number
// would be read as the answer to how long clients keep the old address.
func TestANameThatDoesNotResolveIsNotAnError(t *testing.T) {
	fake := startFakeDNS(t, nil, 0)
	answer, err := testExchange(2*time.Second).lookup(context.Background(), fake.Addr, "core.example.com.", domain.TrafficRecordA)
	if err != nil {
		t.Fatalf("a name that does not resolve was an error: %v", err)
	}
	if answer.Found {
		t.Fatalf("answer = %+v, want nothing found", answer)
	}
}

// The address rules apply to the DNS server and to every resolver, by the same
// guard every other call this server makes goes through.
func TestTheDNSServerAndEveryResolverGoThroughTheAddressRules(t *testing.T) {
	exchange := miekgExchange{guard: outboundGuard{resolve: fixedResolver(map[string][]string{
		"ns.example.invalid": {"169.254.169.254"},
	})}, timeout: time.Second}
	plan := domain.TrafficDNSPlan{Server: "169.254.169.254", Zone: "example.com.", Resolvers: []string{"127.0.0.1"}}
	if _, err := exchange.update(context.Background(), plan.Server, plan, testKey()); err == nil || !strings.Contains(err.Error(), "link-local") {
		t.Fatalf("an update to the metadata address was refused with %v", err)
	}
	if _, err := exchange.lookup(context.Background(), "127.0.0.1", "core.example.com.", domain.TrafficRecordA); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("a lookup at loopback was refused with %v", err)
	}
	// A name is resolved once and the rules are read on what it answered, so a
	// resolver written as a hostname cannot hide a refused address.
	if _, err := exchange.lookup(context.Background(), "ns.example.invalid", "core.example.com.", domain.TrafficRecordA); err == nil || !strings.Contains(err.Error(), "link-local") {
		t.Fatalf("a resolver whose name resolves to the metadata address was refused with %v", err)
	}
}
