package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The API of a protection group's traffic switch: writing one down, reading it
// back, carrying it out, and looking from outside to see whether it worked.
//
// Who may do what, and why the three are not one grant:
//
//   - reading needs protection-groups:read, like the group itself.
//   - changing it needs protection-groups:declare-authority, the same grant as
//     changing who may declare a disaster for the group. Where a group's
//     traffic goes is the same kind of authority as who may say the primary is
//     dead, and somebody who may edit a group's recovery targets is not
//     thereby somebody who may point its name at a host of their choosing.
//   - carrying one out, and looking from outside, need
//     protection-groups:switch-traffic. It is the only action here that
//     changes anything outside this server.
//
// What a read may say about a credential is its reference and whether this
// server can read it. Never what it holds; see credentials.go.

const (
	// trafficAuthorityAction is the grant for changing where a group's traffic
	// goes. It is the one this branch's design gives to changing a group's
	// declarers and its controllers, for the same reason.
	trafficAuthorityAction = domain.DeclareAuthority
	// trafficSwitchAction is the grant for actually moving traffic, and for
	// looking from outside to settle whether it moved.
	trafficSwitchAction = "switch-traffic"
)

// Bounds on one switch. Each caps what one operator's typing costs on a
// disaster day, not a judgement about how a fleet should be arranged.
const (
	trafficHeaderLimit   = 8
	trafficRecordLimit   = 32
	trafficResolverLimit = 8
	trafficNoteLimit     = 1000
	// trafficTTLLimit is the longest TTL a moved record may carry: a day.
	// Longer than that on a name that fails over is a typing slip.
	trafficTTLLimit = 86400
	// trafficTimeoutLimit is the longest one call may be given. A DNS server or
	// a load balancer answers in under a minute or it is not answering.
	trafficTimeoutLimit = 60
)

// trafficHeaderPattern is an HTTP header name, and trafficFieldPattern a key in
// a credential file.
var (
	trafficHeaderPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,62}$`)
	trafficFieldPattern  = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,62}$`)
	// trafficNamePattern is a DNS name as a zone file writes one, with or
	// without its trailing dot. A wildcard is refused: a switch moves names an
	// operator wrote down, and "*" is not one of them.
	trafficNamePattern = regexp.MustCompile(`^([a-zA-Z0-9_]([a-zA-Z0-9_-]{0,61}[a-zA-Z0-9_])?\.)+[a-zA-Z]{2,63}\.?$`)
)

// trafficRefusedHeaders are headers a switch may not set. Each would either be
// set by the transport anyway or change what the request means, and a header
// an operator sets expecting one thing and gets another is worse than one they
// cannot set.
var trafficRefusedHeaders = map[string]bool{
	"host": true, "content-type": true, "content-length": true,
	"connection": true, "transfer-encoding": true, "upgrade": true,
}

// trafficSwitchBody is a switch as the API answers with it.
type trafficSwitchBody struct {
	domain.TrafficSwitch
	// Credentials is every credential this switch names, each with whether this
	// server can read it today. It is how an operator finds out before the day
	// that a file was never written, rather than on it.
	Credentials []credentialState `json:"credentials"`
	// Attempts are the switches carried out, newest first, and OpenAttempt the
	// one that never heard an answer, if there is one.
	Attempts     []domain.TrafficSwitchAttempt `json:"attempts"`
	OpenAttempt  *domain.TrafficSwitchAttempt  `json:"openAttempt,omitempty"`
	OutcomeNames []domain.TrafficSwitchOutcome `json:"outcomeNames"`
}

// trafficGroup is the group this request is about, with the caller's scope
// checked against its tags exactly as a group read or write checks it.
func (s *Server) trafficGroup(w http.ResponseWriter, r *http.Request, action string) (domain.ProtectionGroup, bool) {
	group, ok := s.store.ProtectionGroup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "protection group not found")
		return domain.ProtectionGroup{}, false
	}
	if !s.authorizeConfiguredScope(r, "protection-groups", action, "", group.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "protection group scope is not assigned")
		return domain.ProtectionGroup{}, false
	}
	return group, true
}

func (s *Server) getTrafficSwitch(w http.ResponseWriter, r *http.Request) {
	group, ok := s.trafficGroup(w, r, "read")
	if !ok {
		return
	}
	record, found := s.store.TrafficSwitch(group.ID)
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "this protection group has no traffic switch written down")
		return
	}
	writeJSON(w, http.StatusOK, s.trafficBody(record))
}

// trafficBody is the switch, its credentials' state and its attempts.
func (s *Server) trafficBody(record domain.TrafficSwitch) trafficSwitchBody {
	body := trafficSwitchBody{
		TrafficSwitch: record,
		Credentials:   s.trafficCredentialStates(record),
		Attempts:      s.store.TrafficSwitchAttempts(record.GroupID),
		OutcomeNames:  domain.TrafficSwitchOutcomes,
	}
	if open, ok := s.store.OpenTrafficSwitchAttempt(record.GroupID); ok {
		body.OpenAttempt = &open
	}
	return body
}

// trafficCredentialStates describes every credential the switch names, in a
// fixed order, each once.
func (s *Server) trafficCredentialStates(record domain.TrafficSwitch) []credentialState {
	refs := []string{}
	if record.DNS != nil && record.DNS.TSIGRef != "" {
		refs = append(refs, record.DNS.TSIGRef)
	}
	if record.Webhook != nil {
		if record.Webhook.CARef != "" {
			refs = append(refs, record.Webhook.CARef)
		}
		for _, header := range record.Webhook.Headers {
			refs = append(refs, header.CredentialRef)
		}
	}
	states := []credentialState{}
	for _, ref := range sortedUnique(refs) {
		states = append(states, s.credentials.describe(ref))
	}
	return states
}

func (s *Server) putTrafficSwitch(w http.ResponseWriter, r *http.Request) {
	group, ok := s.trafficGroup(w, r, trafficAuthorityAction)
	if !ok {
		return
	}
	var body domain.TrafficSwitch
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	body.GroupID = group.ID
	body.Updated = domain.TrafficAuthorship{By: s.subjectFromRequest(r)}
	if code, err := s.validateTrafficSwitch(r.Context(), &body); err != nil {
		writeError(w, http.StatusBadRequest, code, err.Error())
		return
	}
	before, had := s.store.TrafficSwitch(group.ID)
	stored := s.store.PutTrafficSwitch(body)
	change := "created"
	var previous *domain.TrafficSwitch
	if had {
		change, previous = "updated", &before
	}
	s.recordTrafficSwitch(r, group, previous, &stored, change, "")
	status := http.StatusCreated
	if had {
		status = http.StatusOK
	}
	writeJSON(w, status, s.trafficBody(stored))
}

func (s *Server) deleteTrafficSwitch(w http.ResponseWriter, r *http.Request) {
	group, ok := s.trafficGroup(w, r, trafficAuthorityAction)
	if !ok {
		return
	}
	before, had := s.store.TrafficSwitch(group.ID)
	if !had {
		writeError(w, http.StatusNotFound, "not_found", "this protection group has no traffic switch written down")
		return
	}
	// An open attempt is the only record that an update may be in flight, and
	// the only reason the next switch is refused. Deleting the switch would take
	// it with it, so the deletion waits until somebody has settled the question
	// from outside. There is nothing urgent about removing a switch, and a
	// deletion is a plausible way to get past a 409 for somebody who does not
	// know what the 409 is protecting.
	if open, inFlight := s.store.OpenTrafficSwitchAttempt(group.ID); inFlight {
		writeError(w, http.StatusConflict, "traffic_switch_in_flight", (&trafficInFlightError{Open: open}).deletionRefusal())
		return
	}
	s.store.DeleteTrafficSwitch(group.ID)
	s.recordTrafficSwitch(r, group, &before, nil, "deleted", "")
	w.WriteHeader(http.StatusNoContent)
}

// switchTraffic moves this group's traffic and reports what the world outside
// says afterwards. It refuses while an earlier attempt is still open: that
// attempt may already have changed the zone, and sending the update again is
// the one thing that must not happen. Settling it is what observe is for.
func (s *Server) switchTraffic(w http.ResponseWriter, r *http.Request) {
	group, ok := s.trafficGroup(w, r, trafficSwitchAction)
	if !ok {
		return
	}
	record, found := s.store.TrafficSwitch(group.ID)
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "this protection group has no traffic switch written down")
		return
	}
	attempt, err := s.carryOutTrafficSwitch(r.Context(), group, record, s.trafficExchange(record), s.subjectFromRequest(r), "")
	var inFlight *trafficInFlightError
	switch {
	case errors.As(err, &inFlight):
		writeError(w, http.StatusConflict, "traffic_switch_in_flight", err.Error())
		return
	case err != nil:
		// Nothing was sent: every credential is read before the first byte
		// leaves, so a refusal here is a switch that has not happened at all.
		writeError(w, http.StatusBadRequest, "traffic_switch_refused", err.Error())
		return
	}
	s.recordTrafficSwitch(r, group, nil, &record, "switched", string(attempt.Outcome))
	writeJSON(w, http.StatusOK, attempt)
}

// observeTrafficSwitch resolves this group's names at the declared resolvers
// and says what they answer. It sends no update, which is why it is also how an
// attempt whose answer was lost is settled.
func (s *Server) observeTrafficSwitch(w http.ResponseWriter, r *http.Request) {
	group, ok := s.trafficGroup(w, r, trafficSwitchAction)
	if !ok {
		return
	}
	record, found := s.store.TrafficSwitch(group.ID)
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "this protection group has no traffic switch written down")
		return
	}
	attempt, open := s.store.OpenTrafficSwitchAttempt(group.ID)
	if !open {
		// Nothing is in flight, so this is a plain look at what the names
		// answer with now, recorded as its own attempt that sent nothing.
		attempt = s.store.PutTrafficSwitchAttempt(s.trafficLookAttempt(record, s.subjectFromRequest(r)))
	}
	settled := s.settleTrafficAttempt(r.Context(), record, attempt, s.trafficExchange(record))
	s.recordTrafficSwitch(r, group, nil, &record, "observed", string(settled.Outcome))
	writeJSON(w, http.StatusOK, settled)
}

// trafficLookAttempt is a look with no update in front of it, carrying what the
// last update learned: when it left, and how long each name's old answer may be
// held for.
//
// Without that, a look taken while clients may still be holding the old address
// reads a resolver serving its cache as proof the switch failed, which is
// exactly what a correct switch looks like in the minutes after it is sent. The
// product already has the number -- the TTL the record carried before the
// update, read by the attempt that sent it -- so the look uses it rather than
// reaching a verdict it has no grounds for.
//
// A group with no attempt that ever sent anything has no window to inherit, and
// the look says so: it claims no old TTL it never read.
func (s *Server) trafficLookAttempt(record domain.TrafficSwitch, subject string) domain.TrafficSwitchAttempt {
	attempt := domain.TrafficSwitchAttempt{
		ID: fmt.Sprintf("ts-%d", time.Now().UnixNano()), GroupID: record.GroupID,
		StartedAt: time.Now().UTC(), Outcome: domain.TrafficUnknown, StartedBy: subject,
	}
	sentAt, before := s.lastTrafficSend(record.GroupID)
	attempt.SentAt = sentAt
	if record.DNS != nil {
		attempt.DNS = &domain.TrafficDNSResult{
			Server: record.DNS.Server, Zone: record.DNS.Zone,
			Records: trafficBeforeResults(*record.DNS, before),
		}
	}
	return attempt
}

// lastTrafficSend is when this group's update last left this server and what
// each name answered before it. A look that sends nothing settles nothing
// without them.
func (s *Server) lastTrafficSend(groupID string) (*time.Time, map[string]trafficBefore) {
	for _, past := range s.store.TrafficSwitchAttempts(groupID) {
		if past.SentAt == nil || past.DNS == nil {
			continue
		}
		return past.SentAt, trafficBeforeFromResults(past.DNS.Records)
	}
	return nil, map[string]trafficBefore{}
}

// trafficExchange is how this server speaks DNS for one switch: the library in
// traffic_switch_dns.go, dialling only addresses the outbound guard allowed.
func (s *Server) trafficExchange(record domain.TrafficSwitch) dnsExchange {
	timeout := dnsTimeout
	if record.DNS != nil && record.DNS.TimeoutSeconds > 0 {
		timeout = time.Duration(record.DNS.TimeoutSeconds) * time.Second
	}
	return miekgExchange{guard: s.outbound, timeout: timeout}
}

// ---- what an operator may write down ----

// validateTrafficSwitch answers for a switch a person wrote. Everything it can
// check without sending anything is checked here, because the alternative is
// finding out on a disaster day.
func (s *Server) validateTrafficSwitch(ctx context.Context, record *domain.TrafficSwitch) (string, error) {
	record.Note = strings.TrimSpace(record.Note)
	if len(record.Note) > trafficNoteLimit {
		return "invalid_note", fmt.Errorf("a note is at most %d characters", trafficNoteLimit)
	}
	if record.Webhook == nil && record.DNS == nil {
		return "fields_required", fmt.Errorf("a traffic switch moves traffic with a webhook, a DNS update, or both; this one names neither")
	}
	if record.Webhook != nil {
		if code, err := s.validateTrafficWebhook(ctx, record.Webhook); err != nil {
			return code, err
		}
	}
	if record.DNS != nil {
		if code, err := s.validateTrafficDNS(ctx, record.DNS); err != nil {
			return code, err
		}
	}
	return "", nil
}

func (s *Server) validateTrafficWebhook(ctx context.Context, hook *domain.TrafficWebhook) (string, error) {
	hook.Method = strings.ToUpper(strings.TrimSpace(hook.Method))
	if hook.Method != http.MethodPost && hook.Method != http.MethodPut {
		return "invalid_webhook", fmt.Errorf("a traffic switch's webhook is a POST or a PUT: it changes something at the far end")
	}
	hook.URL = strings.TrimSpace(hook.URL)
	parsed, err := url.ParseRequestURI(hook.URL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "invalid_webhook", fmt.Errorf("a webhook URL is an http or https URL with a host")
	}
	if parsed.User != nil {
		return "invalid_webhook", fmt.Errorf("a webhook URL does not carry a username or a password: put the credential in the credential directory and name a header for it")
	}
	if problem, refused := s.trafficAddressAllowed(ctx, parsed.Hostname()); refused {
		return "invalid_webhook", fmt.Errorf("this webhook cannot be reached: %s", problem)
	}
	if code, err := validateTrafficTrust(hook); err != nil {
		return code, err
	}
	// The certificate authority is read now, so a file that was never written
	// is found when the switch is saved rather than on the day. Nothing read is
	// kept here, and the refusal names the reference and never its contents.
	if hook.TrustMode == trustCA {
		if _, err := s.credentials.pem(hook.CARef); err != nil {
			return "invalid_webhook", err
		}
	}
	if code, err := s.validateTrafficHeaders(hook); err != nil {
		return code, err
	}
	if err := trafficCredentialOverPlainHTTP(*hook); err != nil {
		return "invalid_webhook", err
	}
	if hook.TimeoutSeconds < 0 || hook.TimeoutSeconds > trafficTimeoutLimit {
		return "invalid_webhook", fmt.Errorf("timeoutSeconds is 1 to %d, or absent for the default", trafficTimeoutLimit)
	}
	if err := validateTrafficBodyTemplate(hook.BodyTemplate); err != nil {
		return "invalid_body_template", err
	}
	hook.BodyTemplate = strings.TrimSpace(hook.BodyTemplate)
	return "", nil
}

// validateTrafficTrust answers for how the webhook's certificate is checked. A
// plain http URL has nothing to check, so it carries no trust; an https one
// must name a way, and the way must be one this server can build a client with.
func validateTrafficTrust(hook *domain.TrafficWebhook) (string, error) {
	hook.TrustMode = strings.TrimSpace(hook.TrustMode)
	hook.CARef = strings.TrimSpace(hook.CARef)
	hook.Pin = strings.TrimSpace(hook.Pin)
	hook.ServerName = strings.TrimSpace(hook.ServerName)
	if strings.HasPrefix(hook.URL, "http://") {
		hook.TrustMode, hook.CARef, hook.Pin, hook.ServerName = "", "", "", ""
		return "", nil
	}
	switch hook.TrustMode {
	case trustSystem:
		if hook.CARef != "" || hook.Pin != "" {
			return "invalid_webhook", fmt.Errorf("a webhook checked against this host's own certificate authorities names neither a CA credential nor a pin")
		}
	case trustCA:
		if !credentialRefPattern.MatchString(hook.CARef) {
			return "invalid_webhook", fmt.Errorf("caRef names the credential holding the certificate authority, as 1 to 64 characters of lowercase letters, digits, _ and -")
		}
	case trustPin:
		if _, err := pinDigest(hook.Pin); err != nil {
			return "invalid_webhook", err
		}
	default:
		return "invalid_webhook", fmt.Errorf("trustMode is %q, %q or %q", trustCA, trustPin, trustSystem)
	}
	return "", nil
}

// trafficCredentialOverPlainHTTP refuses a header credential on a plain http
// URL. A header's value is read out of the credential directory, and over http
// it crosses the network as typed: anybody on the path between this server and
// the far end reads the token that moves this bank's traffic, and can send it
// again themselves at any time. Nothing authenticates the far end either, so
// the token may be read by whoever answered rather than by whoever was meant to.
//
// It is refused when the switch is saved, so this is found in review and not on
// the day, and again before the credential is read for a send, so a switch
// written down before this rule existed does not put the token on the wire.
//
// A plain http webhook that carries no credential is still allowed: a load
// balancer's API on a management network often speaks it, there is nothing on
// the wire for anybody to take, and refusing it would push an operator into not
// recording the switch at all.
func trafficCredentialOverPlainHTTP(hook domain.TrafficWebhook) error {
	if !strings.HasPrefix(strings.TrimSpace(hook.URL), "http://") || len(hook.Headers) == 0 {
		return nil
	}
	header := hook.Headers[0]
	return fmt.Errorf("header %s carries credential %s, and %s is plain http, where anybody on the path reads it and can send it again: give this webhook an https URL and a trustMode, or ask the far end for a way in that needs no credential",
		header.Name, header.CredentialRef, hook.URL)
}

func (s *Server) validateTrafficHeaders(hook *domain.TrafficWebhook) (string, error) {
	if len(hook.Headers) > trafficHeaderLimit {
		return "invalid_webhook", fmt.Errorf("a webhook carries at most %d headers", trafficHeaderLimit)
	}
	seen := map[string]bool{}
	for i := range hook.Headers {
		header := &hook.Headers[i]
		header.Name = strings.TrimSpace(header.Name)
		header.CredentialRef = strings.TrimSpace(header.CredentialRef)
		header.Field = strings.TrimSpace(header.Field)
		if !trafficHeaderPattern.MatchString(header.Name) {
			return "invalid_webhook", fmt.Errorf("%q is not a header name", header.Name)
		}
		if trafficRefusedHeaders[strings.ToLower(header.Name)] {
			return "invalid_webhook", fmt.Errorf("%s is set by this server, not by a switch", header.Name)
		}
		if seen[strings.ToLower(header.Name)] {
			return "invalid_webhook", fmt.Errorf("header %s is listed twice", header.Name)
		}
		seen[strings.ToLower(header.Name)] = true
		if !credentialRefPattern.MatchString(header.CredentialRef) {
			return "invalid_webhook", fmt.Errorf("header %s names no credential: a header's value comes from a file in the credential directory, never from this record", header.Name)
		}
		if !trafficFieldPattern.MatchString(header.Field) {
			return "invalid_webhook", fmt.Errorf("header %s names no field of credential %s", header.Name, header.CredentialRef)
		}
	}
	if hook.Headers == nil {
		hook.Headers = []domain.TrafficHeader{}
	}
	return "", nil
}

func (s *Server) validateTrafficDNS(ctx context.Context, plan *domain.TrafficDNSPlan) (string, error) {
	plan.Server = strings.TrimSpace(plan.Server)
	if plan.Server == "" {
		return "fields_required", fmt.Errorf("a DNS update names the server it is sent to")
	}
	if code, err := s.validateTrafficEndpoint(ctx, plan.Server, "the DNS server"); err != nil {
		return code, err
	}
	plan.Zone = canonicalDNSName(plan.Zone)
	if !trafficNamePattern.MatchString(plan.Zone) {
		return "invalid_zone", fmt.Errorf("zone is a DNS name, such as example.com")
	}
	if !credentialRefPattern.MatchString(plan.TSIGRef) {
		return "invalid_tsig", fmt.Errorf("tsigRef names the credential holding the TSIG algorithm, key name and secret; an unsigned update is one anybody on the path could have sent")
	}
	// The key is read now, so that a missing file or a wrong algorithm is
	// found when the switch is written down rather than on the day. Nothing
	// read is kept, and the refusal names the file and never its contents.
	if _, err := s.trafficTSIGKey(plan.TSIGRef); err != nil {
		return "invalid_tsig", err
	}
	if code, err := validateTrafficRecords(plan); err != nil {
		return code, err
	}
	return s.validateTrafficResolvers(ctx, plan)
}

func validateTrafficRecords(plan *domain.TrafficDNSPlan) (string, error) {
	if len(plan.Records) == 0 {
		return "fields_required", fmt.Errorf("a DNS update names at least one record to change")
	}
	if len(plan.Records) > trafficRecordLimit {
		return "invalid_record", fmt.Errorf("a DNS update changes at most %d records", trafficRecordLimit)
	}
	seen := map[string]bool{}
	for i := range plan.Records {
		record := &plan.Records[i]
		record.Name = canonicalDNSName(record.Name)
		record.Type = strings.ToUpper(strings.TrimSpace(record.Type))
		record.Value = strings.TrimSpace(record.Value)
		if !trafficNamePattern.MatchString(record.Name) {
			return "invalid_record", fmt.Errorf("%q is not a DNS name", record.Name)
		}
		if !strings.HasSuffix(record.Name, "."+plan.Zone) && record.Name != plan.Zone {
			return "invalid_record", fmt.Errorf("%s is not in the zone %s, and a server that holds one zone will refuse an update about another",
				strings.TrimSuffix(record.Name, "."), strings.TrimSuffix(plan.Zone, "."))
		}
		key := record.Name + "|" + record.Type
		if seen[key] {
			return "invalid_record", fmt.Errorf("%s %s is listed twice; one record is set to one value", record.Type, strings.TrimSuffix(record.Name, "."))
		}
		seen[key] = true
		// The value is where this customer's traffic is being sent. It is not
		// an address this server dials, so the rules that bound what this
		// server may dial deliberately do not apply to it: a replacement server
		// on 10.x is the ordinary case.
		if _, err := recordRR(*record); err != nil {
			return "invalid_record", err
		}
		if record.TTL < 0 || record.TTL > trafficTTLLimit {
			return "invalid_record", fmt.Errorf("a TTL is 0 to %d seconds; on a name that fails over it is the time clients keep the old address", trafficTTLLimit)
		}
	}
	return "", nil
}

func (s *Server) validateTrafficResolvers(ctx context.Context, plan *domain.TrafficDNSPlan) (string, error) {
	if len(plan.Resolvers) == 0 {
		return "fields_required", fmt.Errorf("a DNS update names at least one resolver to check the result at: a server answering its own update proves nothing")
	}
	if len(plan.Resolvers) > trafficResolverLimit {
		return "invalid_resolver", fmt.Errorf("a DNS update is checked at at most %d resolvers", trafficResolverLimit)
	}
	seen := map[string]bool{}
	for i, resolver := range plan.Resolvers {
		resolver = strings.TrimSpace(resolver)
		plan.Resolvers[i] = resolver
		if seen[resolver] {
			return "invalid_resolver", fmt.Errorf("resolver %s is listed twice", resolver)
		}
		seen[resolver] = true
		if code, err := s.validateTrafficEndpoint(ctx, resolver, "resolver "+resolver); err != nil {
			return code, err
		}
	}
	if plan.TimeoutSeconds < 0 || plan.TimeoutSeconds > trafficTimeoutLimit {
		return "invalid_timeout", fmt.Errorf("timeoutSeconds is 1 to %d, or absent for the default", trafficTimeoutLimit)
	}
	return "", nil
}

// validateTrafficEndpoint answers for one host this server will dial: the DNS
// server, or a resolver. It is written as host or host:port.
func (s *Server) validateTrafficEndpoint(ctx context.Context, endpoint, what string) (string, error) {
	host := endpoint
	if split, port, err := net.SplitHostPort(endpoint); err == nil {
		host = split
		if number, err := net.LookupPort("udp", port); err != nil || number < 1 || number > 65535 {
			return "invalid_address", fmt.Errorf("%s names port %q, which is not a port between 1 and 65535", what, port)
		}
	}
	if strings.TrimSpace(host) == "" {
		return "invalid_address", fmt.Errorf("%s names no host", what)
	}
	if problem, refused := s.trafficAddressAllowed(ctx, host); refused {
		return "invalid_address", fmt.Errorf("%s cannot be reached: %s", what, problem)
	}
	return "", nil
}

// trafficAddressAllowed puts a host through the same rules every other call
// this server makes goes through, when a switch is written down rather than
// only when it is sent. It refuses an address the rules refuse, and a name
// that resolves to one.
//
// A name that does not resolve at all is not refused: DNS being down is not a
// reason an operator cannot write down their failover plan, and what a read
// says about such a switch is that the name does not resolve today. Every send
// goes through the guard again, so nothing here is the only check.
func (s *Server) trafficAddressAllowed(ctx context.Context, host string) (string, bool) {
	if addr, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		if err := s.outbound.allow(addr); err != nil {
			return err.Error(), true
		}
		return "", false
	}
	lookup, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	if _, err := s.outbound.addressesFor(lookup, host); err != nil {
		if strings.Contains(err.Error(), "does not dial") {
			return err.Error(), true
		}
		return err.Error(), false
	}
	return "", false
}

// ---- the audit record ----

// recordTrafficSwitch writes one change, field by field. Where a bank's
// traffic goes is worth naming rather than recording as a bare "a PUT
// succeeded". A credential reference is a file name and is recorded; nothing
// read from that file ever is.
func (s *Server) recordTrafficSwitch(r *http.Request, group domain.ProtectionGroup, before, after *domain.TrafficSwitch, change, outcome string) {
	metadata := map[string]string{
		"scope": r.Header.Get("X-KloudView-Scope"), "groupId": group.ID,
		"group": auditCut(group.Name, ruleValueLimit), "change": change,
	}
	switch change {
	case "switched", "observed":
		metadata["outcome"] = outcome
	default:
		metadata["fields"] = plainJSON(diffFields(trafficFields(before), trafficFields(after)))
	}
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(), Actor: s.subjectFromRequest(r),
		Action: domain.AuditTrafficSwitch, Target: "/api/v1/protection-groups/" + group.ID + "/traffic-switch",
		Result: "succeeded", SourceIP: r.RemoteAddr, Metadata: metadata,
	})
}

// trafficFields is a switch as the audit log keeps it, by JSON name. A nil
// switch is one that did not exist, so every field reads as added or removed.
func trafficFields(record *domain.TrafficSwitch) map[string]json.RawMessage {
	fields := map[string]json.RawMessage{}
	if record == nil {
		return fields
	}
	_ = json.Unmarshal([]byte(plainJSON(record)), &fields)
	for _, name := range []string{"groupId", "updated"} {
		delete(fields, name)
	}
	return fields
}
