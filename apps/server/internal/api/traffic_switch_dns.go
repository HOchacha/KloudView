package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"syscall"
	"time"

	"github.com/miekg/dns"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// This is the only file in the server that speaks DNS, and the only one that
// imports github.com/miekg/dns. Everything above it talks to dnsExchange, so
// dropping the dependency means deleting this file and its test and leaving a
// traffic switch that does webhooks.
//
// Why a library at all, when this server hand-rolls most of what it needs.
//
// A TSIG-signed RFC 2136 UPDATE is not a format you can be nearly right about.
// The signature covers the message in a prescribed wire order with a prescribed
// request-MAC chaining rule, the prerequisite and update sections have meanings
// that BIND and Windows DNS both enforce, and a message that is subtly wrong
// comes back as REFUSED or FORMERR with nothing saying which byte was wrong.
// Validating a hand-rolled implementation against a hand-rolled fake proves
// only that the two agree with each other: both would carry the same
// misreading of the RFC, and the first real proof would be a bank's failover
// day. miekg/dns is the implementation BIND's own interoperability testing is
// done against, and a silently rejected or silently misdirected update on that
// day is the worst outcome this product has.
//
// It is pinned at v1.1.62 and used through one interface so that judgement can
// be revisited without touching anything else.

// dnsExchange is the whole of what the traffic switch asks of a DNS library:
// send one signed update, and ask one resolver one question.
type dnsExchange interface {
	// update sends one RFC 2136 UPDATE to server, signed with key, replacing
	// each record's whole RRset. It reports what the server answered, which is
	// context and never a verdict: see domain/traffic_switch.go.
	update(ctx context.Context, server string, plan domain.TrafficDNSPlan, key tsigKey) (dnsUpdateAnswer, error)
	// lookup asks resolver for one name of one type, from outside, and reports
	// what it answered. This is the only evidence that a switch took effect.
	lookup(ctx context.Context, resolver, name, recordType string) (dnsLookupAnswer, error)
}

// tsigKey is a TSIG key as the credential directory holds it. The secret is
// here and nowhere else: it is read from the file at the moment of a switch,
// passed down, and never written to a record, an answer, a log line or an
// error. Nothing in this file prints it, and dnsError below exists so that a
// library error carrying a key name cannot grow into one that carries a key.
type tsigKey struct {
	// Algorithm is the canonical algorithm name, such as "hmac-sha256.".
	Algorithm string
	// Name is the key's own name, canonical and fully qualified.
	Name string
	// Secret is the base64 the file holds.
	Secret string
}

// tsigAlgorithms are the algorithms this server will sign with, by the name an
// operator writes in the credential file. HMAC-MD5 is not among them: it is
// deprecated in the library and in every DNS server worth updating.
var tsigAlgorithms = map[string]string{
	"hmac-sha224": dns.HmacSHA224,
	"hmac-sha256": dns.HmacSHA256,
	"hmac-sha384": dns.HmacSHA384,
	"hmac-sha512": dns.HmacSHA512,
}

// tsigAlgorithmNames is the list a refusal offers, in a fixed order.
var tsigAlgorithmNames = []string{"hmac-sha224", "hmac-sha256", "hmac-sha384", "hmac-sha512"}

// dnsUpdateAnswer is what the DNS server said about the update.
type dnsUpdateAnswer struct {
	// Rcode is the answer's code, by name: NOERROR, REFUSED, NOTAUTH.
	Rcode string
	// Accepted is Rcode == NOERROR, and means only that: the server took the
	// message. Whether it changed anything is read from the resolvers.
	Accepted bool
}

// dnsLookupAnswer is one resolver's answer about one name.
type dnsLookupAnswer struct {
	// Values are the addresses it answered with, in the order they arrived.
	Values []string
	// TTL is the smallest TTL in the answer, which is the RRset's: a resolver
	// counts an RRset down as a whole.
	TTL int
	// Found is whether the name answered with anything at all. A name that
	// does not exist yet is not an error; it is a name with no old TTL.
	Found bool
}

// dnsTimeout is how long one exchange is given when a plan names none. A DNS
// server answers in milliseconds or it is not going to.
const dnsTimeout = 5 * time.Second

// lostAnswerError is a failure that leaves nobody able to say whether the
// message arrived. It is its own type because the two readings of "it failed"
// call for two different actions. A connection that was refused means nothing
// arrived, and that switch can be written off. An answer that never came back
// means the server may have carried the update out, and the only honest next
// step is to look from outside rather than to send it again.
type lostAnswerError struct{ err error }

func (e lostAnswerError) Error() string { return e.err.Error() }
func (e lostAnswerError) Unwrap() error { return e.err }

// trafficAnswerLost reports whether this failure left the far end holding a
// request nobody can account for.
func trafficAnswerLost(err error) bool {
	var lost lostAnswerError
	return errors.As(err, &lost)
}

// neverArrived reports whether this failure proves the message reached nobody:
// the host did not resolve, nothing was listening, or there was no way to the
// network it is on. Everything else that goes wrong is a message that may have
// arrived, and is read as one.
func neverArrived(err error) bool {
	var resolution *net.DNSError
	if errors.As(err, &resolution) {
		return true
	}
	return errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EHOSTUNREACH) ||
		errors.Is(err, syscall.ENETUNREACH)
}

// miekgExchange is dnsExchange over github.com/miekg/dns, dialling only
// addresses the outbound guard allowed.
type miekgExchange struct {
	guard   outboundGuard
	timeout time.Duration
}

func (e miekgExchange) exchangeTimeout() time.Duration {
	if e.timeout > 0 {
		return e.timeout
	}
	return dnsTimeout
}

// dialAddress is the address an exchange is sent to: the host resolved once by
// the guard, the rules applied, and the socket pinned to the address that
// passed. There is no second resolution for anybody to answer differently, and
// a resolver that is itself a name cannot become a loopback address between
// the check and the connection.
//
// A name with several addresses is spoken to at the first of them and no
// other. Trying the next one after a timeout is the obvious thing and is wrong
// here: an update that timed out may have arrived, so a second address would
// be a second update, which is the one thing a switch must never send. A name
// whose first address is down is settled by looking from outside, like every
// other lost answer.
func (e miekgExchange) dialAddress(ctx context.Context, server string, defaultPort string) (string, error) {
	host, port := server, defaultPort
	if split, splitPort, err := net.SplitHostPort(server); err == nil {
		host, port = split, splitPort
	}
	addresses, err := e.guard.addressesFor(ctx, host)
	if err != nil {
		return "", err
	}
	number, err := net.LookupPort("udp", port)
	if err != nil || number < 1 || number > 65535 {
		return "", fmt.Errorf("%q does not name a port between 1 and 65535", server)
	}
	return netip.AddrPortFrom(addresses[0], uint16(number)).String(), nil
}

// update sends the UPDATE over TCP. Not UDP: an update of several records
// signed with HMAC-SHA512 passes 512 bytes easily, and a truncated update is
// one that silently did less than was asked. TCP also means a server that dies
// mid-exchange is a closed connection rather than a silence indistinguishable
// from a dropped packet.
func (e miekgExchange) update(ctx context.Context, server string, plan domain.TrafficDNSPlan, key tsigKey) (dnsUpdateAnswer, error) {
	address, err := e.dialAddress(ctx, server, "53")
	if err != nil {
		return dnsUpdateAnswer{}, err
	}
	message, err := updateMessage(plan, key)
	if err != nil {
		return dnsUpdateAnswer{}, err
	}
	client := &dns.Client{
		Net:     "tcp",
		Timeout: e.exchangeTimeout(),
		// The library's own HMAC, keyed by the key's own name, which is how it
		// verifies the answer's signature as well as signing the request. The
		// map lives for this one exchange and is not kept anywhere.
		TsigSecret: map[string]string{key.Name: key.Secret},
	}
	answer, _, err := client.ExchangeContext(ctx, message, address)
	if errors.Is(err, dns.ErrAuth) {
		// A NOTAUTH answer is one the library will not verify the signature of,
		// because a server that refuses the key cannot be trusted to sign its
		// refusal. It arrives here as an error rather than as a code, and it is
		// the answer an operator sees when the key is not the one the zone
		// allows, so it is reported as the code it is.
		return dnsUpdateAnswer{Rcode: "NOTAUTH"}, errors.New("the DNS server answered NOTAUTH: it will not accept this TSIG key for this zone")
	}
	if err != nil {
		return dnsUpdateAnswer{}, dnsError(err, key)
	}
	rcode := dns.RcodeToString[answer.Rcode]
	if rcode == "" {
		rcode = fmt.Sprintf("rcode %d", answer.Rcode)
	}
	return dnsUpdateAnswer{Rcode: rcode, Accepted: answer.Rcode == dns.RcodeSuccess}, nil
}

// updateMessage is the UPDATE itself: for each record, delete whatever that
// name and type answers with today and insert what it must answer with now.
// The two together are one atomic replacement, which is what a switch means;
// an insert on its own would leave the failed server's address answering
// alongside the replacement's, and half the clients going to a dead host is
// worse than none of them moving.
func updateMessage(plan domain.TrafficDNSPlan, key tsigKey) (*dns.Msg, error) {
	message := new(dns.Msg)
	message.SetUpdate(dns.Fqdn(plan.Zone))
	for _, record := range plan.Records {
		resource, err := recordRR(record)
		if err != nil {
			return nil, err
		}
		message.RemoveRRset([]dns.RR{resource})
		message.Insert([]dns.RR{resource})
	}
	if key.Name == "" || key.Secret == "" {
		// Unreachable from the API, which refuses a plan without a TSIG
		// reference. Here so that no later caller can send an unsigned update:
		// an unsigned UPDATE is one anybody on the path could have sent.
		return nil, errors.New("an RFC 2136 update is not sent without a TSIG key")
	}
	message.SetTsig(key.Name, key.Algorithm, 300, time.Now().Unix())
	return message, nil
}

// recordRR is one record as the wire carries it.
func recordRR(record domain.TrafficRecord) (dns.RR, error) {
	address, err := netip.ParseAddr(strings.TrimSpace(record.Value))
	if err != nil {
		return nil, fmt.Errorf("%s is not an address", record.Value)
	}
	header := dns.RR_Header{Name: dns.Fqdn(record.Name), Class: dns.ClassINET, Ttl: uint32(record.TTL)}
	switch record.Type {
	case domain.TrafficRecordA:
		if !address.Unmap().Is4() {
			return nil, fmt.Errorf("%s is not an IPv4 address, so it cannot be an A record", record.Value)
		}
		header.Rrtype = dns.TypeA
		return &dns.A{Hdr: header, A: net.IP(address.Unmap().AsSlice())}, nil
	case domain.TrafficRecordAAAA:
		if address.Unmap().Is4() {
			return nil, fmt.Errorf("%s is an IPv4 address, so it cannot be an AAAA record", record.Value)
		}
		header.Rrtype = dns.TypeAAAA
		return &dns.AAAA{Hdr: header, AAAA: net.IP(address.AsSlice())}, nil
	default:
		return nil, fmt.Errorf("%q is not a record type this server moves; it moves %s and %s", record.Type, domain.TrafficRecordA, domain.TrafficRecordAAAA)
	}
}

// lookup asks one resolver what a name answers with now. It is a plain
// recursive question, because what matters is what a client of this customer's
// would be told, not what the authoritative server believes.
func (e miekgExchange) lookup(ctx context.Context, resolver, name, recordType string) (dnsLookupAnswer, error) {
	address, err := e.dialAddress(ctx, resolver, "53")
	if err != nil {
		return dnsLookupAnswer{}, err
	}
	question := dns.Fqdn(name)
	qtype := dns.TypeA
	if recordType == domain.TrafficRecordAAAA {
		qtype = dns.TypeAAAA
	}
	message := new(dns.Msg)
	message.SetQuestion(question, qtype)
	message.RecursionDesired = true
	client := &dns.Client{Net: "udp", Timeout: e.exchangeTimeout()}
	answer, _, err := client.ExchangeContext(ctx, message, address)
	if err != nil {
		return dnsLookupAnswer{}, err
	}
	if answer.Truncated {
		// A truncated answer holds some of the addresses and not the rest, and
		// a verdict read off some of them could call a switch done while the
		// failed server's address is still being handed out. Asked again over
		// TCP, which is what a resolver does.
		tcp := &dns.Client{Net: "tcp", Timeout: e.exchangeTimeout()}
		answer, _, err = tcp.ExchangeContext(ctx, message, address)
		if err != nil {
			return dnsLookupAnswer{}, err
		}
	}
	switch answer.Rcode {
	case dns.RcodeSuccess, dns.RcodeNameError:
	default:
		return dnsLookupAnswer{}, fmt.Errorf("answered %s", dns.RcodeToString[answer.Rcode])
	}
	// A resolver that answers about another name is answering a question
	// nobody asked. Believing it would let one misdirected answer read as a
	// switch that worked, which is the failure this whole item is about.
	if len(answer.Question) != 1 || !strings.EqualFold(answer.Question[0].Name, question) || answer.Question[0].Qtype != qtype {
		return dnsLookupAnswer{}, fmt.Errorf("answered about %s, which is not what was asked", questionName(answer))
	}
	found := dnsLookupAnswer{}
	for _, resource := range answer.Answer {
		if !strings.EqualFold(resource.Header().Name, question) || resource.Header().Rrtype != qtype {
			// A CNAME in the chain, or a record about something else riding
			// along. Neither is this name's address.
			continue
		}
		value := ""
		switch typed := resource.(type) {
		case *dns.A:
			value = typed.A.String()
		case *dns.AAAA:
			value = typed.AAAA.String()
		}
		if value == "" {
			continue
		}
		if !found.Found || int(resource.Header().Ttl) < found.TTL {
			found.TTL = int(resource.Header().Ttl)
		}
		found.Found = true
		found.Values = append(found.Values, value)
	}
	return found, nil
}

// questionName is what an answer claims to be about, for the refusal above.
func questionName(answer *dns.Msg) string {
	if len(answer.Question) == 0 {
		return "no question at all"
	}
	return strings.TrimSuffix(answer.Question[0].Name, ".")
}

// dnsError is a library error with nothing of the key in it, and with whether
// the message may have arrived read off it. miekg reports a bad signature as
// its own sentinel values, which carry no secret, but an error from a future
// version is not something to take on trust when the thing it might carry is
// the key that can move a bank's traffic.
//
// An unverifiable answer is a lost answer and not a refusal. The server sent
// something, this server will not believe it, and a server whose signature
// cannot be checked may have applied the update all the same.
func dnsError(err error, key tsigKey) error {
	switch {
	case errors.Is(err, dns.ErrSig):
		return lostAnswerError{errors.New("the answer's TSIG signature is not the one this key produces, so the answer did not come from the server this key is shared with")}
	case errors.Is(err, dns.ErrTime):
		return lostAnswerError{errors.New("the answer was signed with a time too far from this server's, so one of the two clocks is wrong")}
	case errors.Is(err, dns.ErrSecret), errors.Is(err, dns.ErrKeyAlg):
		// Signing happens before the message goes on the wire, so a key that
		// cannot sign is a message that was never sent.
		return errors.New("the TSIG key this switch names cannot sign: check its algorithm")
	}
	arrived := !neverArrived(err)
	if key.Secret != "" && strings.Contains(err.Error(), key.Secret) {
		err = errors.New("the DNS server could not be reached")
	}
	if arrived {
		return lostAnswerError{err}
	}
	return err
}
