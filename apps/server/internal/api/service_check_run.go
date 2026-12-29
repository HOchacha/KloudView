package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Taking one reading. Everything here goes out through the outbound guard, so
// there is one place that decides what this server may dial and the rules
// cannot be reached around by adding a check kind.
//
// Three things are true of every reading below and are worth saying once:
//
//   - the outcome starts unknown. Only a code path that read what it asked for
//     moves it, so a path that forgets to decide reports unknown rather than
//     "answered". Silence is never success.
//   - what was proven and what was not is written out in words, every time. A
//     reader who takes "answered" for "the service is well" is the failure this
//     record exists to prevent, and the honest answer to most of what a
//     recovery wants to know is that this check cannot see it.
//   - nothing is written down. A reading is returned and never stored: the
//     answer to "was this true a minute ago" is to ask again.

// runServiceCheck takes one reading now, because a person asked for one.
func (s *Server) runServiceCheck(w http.ResponseWriter, r *http.Request) {
	check, ok := s.store.ServiceCheck(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "service check not found")
		return
	}
	if !s.authorizeResourceTarget(r, "protection-groups", "read", check.NodeID) {
		writeError(w, http.StatusForbidden, "access_denied", fmt.Sprintf("node %s scope is not assigned", check.NodeID))
		return
	}
	result := s.readServiceCheck(r.Context(), check)
	// A reading is not a write, but it is this server opening a connection to
	// a customer's service, so who asked and what came back is on the record.
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(), Actor: s.subjectFromRequest(r),
		Action: domain.AuditServiceCheckRun, Target: "/api/v1/service-checks/" + check.ID + "/run", Result: "succeeded", SourceIP: r.RemoteAddr,
		Metadata: map[string]string{
			"scope": r.Header.Get("X-KloudView-Scope"), "checkId": check.ID,
			"nodeId": check.NodeID, "service": auditCut(check.Service, ruleValueLimit),
			"check": auditCut(check.Name, ruleValueLimit), "kind": string(check.Kind),
			"target": result.Target, "outcome": string(result.Outcome),
			"summary": auditCut(result.Summary, ruleValueLimit),
		},
	})
	writeJSON(w, http.StatusOK, result)
}

// readServiceCheck is the one way a reading is taken, from the API and from
// anything else that wants one.
func (s *Server) readServiceCheck(ctx context.Context, check domain.ServiceCheck) domain.ServiceCheckResult {
	result := domain.ServiceCheckResult{
		CheckID: check.ID, NodeID: check.NodeID, Service: check.Service, Name: check.Name,
		Kind: check.Kind, Target: net.JoinHostPort(check.Address, strconv.Itoa(check.Port)),
		Outcome: domain.ServiceCheckUnknown, StartedAt: time.Now().UTC(),
		Proven: []string{}, NotProven: []string{}, Readings: []domain.ServiceCheckReading{},
	}
	if check.Disabled {
		return finish(result, fmt.Sprintf("this check is switched off, so nothing was asked of %s", result.Target))
	}
	if check.Kind == domain.ServiceCheckMySQL {
		// Nothing is dialled, so nothing is resolved and no slot is taken: a
		// check this server cannot run must not hold one another check is
		// waiting for. See readMySQLCheck.
		return s.readMySQLCheck(result)
	}
	timeout := time.Duration(check.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = domain.ServiceCheckTimeoutDefault * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// The bounds, taken in this order so a second reading of one check does
	// not sit on a slot every other check is waiting for.
	release, ok := serviceCheckRuns.hold(ctx, check.ID)
	if !ok {
		return finish(result, fmt.Sprintf("another reading of this check was already running and did not finish within %s, so nothing was asked of %s", plainDuration(timeout), result.Target))
	}
	defer release()
	slot, ok := serviceCheckSlots.hold(ctx)
	if !ok {
		return finish(result, fmt.Sprintf("this server was already taking the %d readings it takes at once and a slot did not come free within %s, so nothing was asked of %s",
			domain.ServiceChecksAtOnce, plainDuration(timeout), result.Target))
	}
	defer slot()

	// The address rules, before any socket is opened, so the refusal names the
	// rule an operator reads rather than a dial error. They are applied again
	// inside the guard when the connection is made: a name that answered
	// differently in between is refused there.
	addresses, err := s.outbound.addressesFor(ctx, check.Address)
	if err != nil {
		return finish(result, fmt.Sprintf("%s was not dialled: %v", result.Target, err))
	}
	if !isLiteral(check.Address) {
		result.Readings = append(result.Readings, domain.ServiceCheckReading{Name: "resolvedTo", Value: joinAddresses(addresses)})
	}

	switch check.Kind {
	case domain.ServiceCheckTCP:
		return s.readTCPCheck(ctx, check, result, timeout)
	case domain.ServiceCheckHTTP:
		return s.readHTTPCheck(ctx, check, result, timeout)
	case domain.ServiceCheckPostgreSQL:
		return s.readPostgreSQLCheck(ctx, check, result, timeout)
	default:
		return finish(result, fmt.Sprintf("%s is not a check this server can take, so nothing was asked of %s", check.Kind, result.Target))
	}
}

// ---- TCP ----

// readTCPCheck opens a connection and reads nothing but whether it stayed
// open. It is the weakest reading this server takes and the record says so.
func (s *Server) readTCPCheck(ctx context.Context, check domain.ServiceCheck, result domain.ServiceCheckResult, timeout time.Duration) domain.ServiceCheckResult {
	conn, err := s.outbound.dialContext(ctx, "tcp", result.Target)
	if err != nil {
		return finish(result, dialFailure(result.Target, check.Port, timeout, err, &result))
	}
	defer conn.Close()
	// A connection that is accepted and dropped at once is a service in
	// trouble, and calling that "answered" would be the worst reading this
	// check could take. One short read tells the two apart: nothing to read
	// means the connection stands, and an immediate end of file means the far
	// end hung up.
	settle := 200 * time.Millisecond
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < settle {
		settle = time.Until(deadline)
	}
	_ = conn.SetReadDeadline(time.Now().Add(settle))
	buffer := make([]byte, 512)
	read, err := conn.Read(buffer)
	switch {
	case read > 0:
		result.Readings = append(result.Readings, domain.ServiceCheckReading{Name: "firstBytes", Value: strconv.Itoa(read)})
		result.Outcome = domain.ServiceCheckAnswered
		result.Proven = append(result.Proven,
			fmt.Sprintf("something accepted a connection on %s and sent %d bytes without being asked, which is what a service that speaks first does", result.Target, read))
	case err == nil || isTimeout(err):
		result.Outcome = domain.ServiceCheckAnswered
		result.Proven = append(result.Proven,
			fmt.Sprintf("something accepted a connection on %s and held it open for %s", result.Target, plainDuration(settle)))
	case errors.Is(err, io.EOF):
		return finish(result, fmt.Sprintf("%s accepted the connection and then closed it before anything could be read, so nothing can be said about the service", result.Target))
	default:
		return finish(result, fmt.Sprintf("%s accepted the connection and then the connection broke, so nothing can be said about the service", result.Target))
	}
	result.NotProven = append(result.NotProven,
		"a connection is not an answer: nothing was asked and nothing was read, so this does not say the service speaks its protocol, let alone that it is serving its data",
		"anything holding that port answers this check, including a process that is listening and stuck")
	return finish(result, fmt.Sprintf("something accepted a connection on %s", result.Target))
}

// ---- HTTP ----

func (s *Server) readHTTPCheck(ctx context.Context, check domain.ServiceCheck, result domain.ServiceCheckResult, timeout time.Duration) domain.ServiceCheckResult {
	trust, err := s.resolveTrust(check.HTTP.Trust)
	if err != nil {
		return finish(result, fmt.Sprintf("%s was not asked: %v", result.Target, err))
	}
	client, err := s.outbound.httpClient(trust, timeout)
	if err != nil {
		return finish(result, fmt.Sprintf("%s was not asked: %v", result.Target, err))
	}
	scheme := "http"
	if check.HTTP.Trust.Uses() {
		scheme = "https"
	}
	address := scheme + "://" + result.Target + check.HTTP.Path
	request, err := http.NewRequestWithContext(ctx, check.HTTP.Method, address, nil)
	if err != nil {
		return finish(result, fmt.Sprintf("%s was not asked: %v", result.Target, err))
	}
	request.Header.Set("User-Agent", "KloudView-service-check")
	response, err := client.Do(request)
	if err != nil {
		return finish(result, httpFailure(result.Target, check, timeout, err, &result))
	}
	defer response.Body.Close()
	result.Readings = append(result.Readings, domain.ServiceCheckReading{Name: "status", Value: strconv.Itoa(response.StatusCode)})
	asked := fmt.Sprintf("%s %s on %s", check.HTTP.Method, check.HTTP.Path, result.Target)
	if !accepts(check.HTTP.AcceptStatus, response.StatusCode) {
		result.Outcome = domain.ServiceCheckNotAsExpected
		result.NotProven = httpNotProven(check, result.NotProven, false)
		return finish(result, fmt.Sprintf("%s answered %d, and this check accepts %s", asked, response.StatusCode, statusList(check.HTTP.AcceptStatus)))
	}
	result.Proven = append(result.Proven,
		fmt.Sprintf("something at %s answered %s %s with %d", result.Target, check.HTTP.Method, check.HTTP.Path, response.StatusCode))
	if trusted := trustProof(check.HTTP.Trust); trusted != "" {
		result.Proven = append(result.Proven, trusted)
	}
	if check.HTTP.BodyContains == "" {
		result.Outcome = domain.ServiceCheckAnswered
		result.NotProven = httpNotProven(check, result.NotProven, false)
		return finish(result, fmt.Sprintf("%s answered %d", asked, response.StatusCode))
	}
	return s.readHTTPBody(check, result, response, asked)
}

// readHTTPBody looks for the string the operator named, reading no more than
// the limit. A string that is not in the part read, of a body that ran past
// the limit, is unknown: the text may be there and this server did not read
// far enough. Saying "not as expected" there would be this server guessing.
func (s *Server) readHTTPBody(check domain.ServiceCheck, result domain.ServiceCheckResult, response *http.Response, asked string) domain.ServiceCheckResult {
	body, err := io.ReadAll(io.LimitReader(response.Body, domain.ServiceCheckBodyLimit+1))
	truncated := len(body) > domain.ServiceCheckBodyLimit
	if truncated {
		body = body[:domain.ServiceCheckBodyLimit]
	}
	result.Readings = append(result.Readings, domain.ServiceCheckReading{Name: "bodyBytesRead", Value: strconv.Itoa(len(body))})
	result.NotProven = httpNotProven(check, result.NotProven, true)
	if err != nil && !truncated {
		// The body ended before it was whole. The text may have been in the
		// part that never arrived.
		return finish(result, fmt.Sprintf("%s answered %d and then the body ended after %d bytes, so this server could not tell whether it contained %q",
			asked, response.StatusCode, len(body), check.HTTP.BodyContains))
	}
	if strings.Contains(string(body), check.HTTP.BodyContains) {
		result.Outcome = domain.ServiceCheckAnswered
		result.Proven = append(result.Proven,
			fmt.Sprintf("what it answered contained %q, which is the text this check was told to look for", check.HTTP.BodyContains))
		return finish(result, fmt.Sprintf("%s answered %d and contained %q", asked, response.StatusCode, check.HTTP.BodyContains))
	}
	if truncated {
		return finish(result, fmt.Sprintf("%s answered %d with a body longer than the %d bytes this server reads, and %q was not in the part it read, so it may be past the limit",
			asked, response.StatusCode, domain.ServiceCheckBodyLimit, check.HTTP.BodyContains))
	}
	result.Outcome = domain.ServiceCheckNotAsExpected
	return finish(result, fmt.Sprintf("%s answered %d and did not contain %q", asked, response.StatusCode, check.HTTP.BodyContains))
}

// httpNotProven is what an HTTP reading leaves open. It is never empty: no
// request this server can make says a service is well.
func httpNotProven(check domain.ServiceCheck, into []string, readBody bool) []string {
	into = append(into, "this is one answer at one moment, and says nothing about the next request")
	if !check.HTTP.Trust.Uses() {
		into = append(into, "nothing authenticated who answered: the reply came over a connection with no TLS, so anything on the path between this server and that address could have produced it")
	}
	if !readBody {
		into = append(into, "the body was not read, so a proxy or a load balancer answering its own canned page answers this check exactly as the service would")
	}
	into = append(into, "whether the service holds the data a recovery needs, which no status code can say")
	return into
}

// trustProof is what a checked certificate adds to a reading, empty where the
// connection had none.
func trustProof(trust domain.ServiceCheckTrust) string {
	switch trust.Mode {
	case trustCA:
		return "its certificate was checked against the authority this check names, so the answer came from a server holding a certificate that authority signed"
	case trustPin:
		return "its certificate is the one certificate this check pins, so the answer came from the server holding that exact certificate"
	case trustSystem:
		return "its certificate was checked against this host's own certificate authorities"
	default:
		return ""
	}
}

// ---- how a reading explains a failure ----

// dialFailure says why a connection could not be made, and sets the outcome.
// A refusal is the one network error that is itself a finding: the host
// answered, and nothing is listening on that port. Everything else -- a
// timeout, a reset, a host that is not there -- is unknown, because a network
// that is not working is not a service that is down.
func dialFailure(target string, port int, timeout time.Duration, err error, result *domain.ServiceCheckResult) string {
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		result.Outcome = domain.ServiceCheckNotAsExpected
		result.Proven = append(result.Proven,
			fmt.Sprintf("the host at %s refused the connection, so it is reachable and nothing is listening on port %d", target, port))
		result.NotProven = append(result.NotProven,
			"which service should have been listening, and whether it is down, not yet started, or listening on another address")
		return fmt.Sprintf("%s refused the connection: the host answered and nothing is listening on port %d", target, port)
	case isTimeout(err), errors.Is(err, context.DeadlineExceeded):
		result.NotProven = append(result.NotProven, "nothing at all: no connection was made, so this says nothing about the service or the host")
		return fmt.Sprintf("%s did not answer within %s, which is a network, a host or a service that is not answering and this check cannot tell which", target, plainDuration(timeout))
	default:
		result.NotProven = append(result.NotProven, "nothing at all: no connection was made, so this says nothing about the service or the host")
		return fmt.Sprintf("%s could not be reached: %s", target, networkWords(err))
	}
}

// httpFailure says why a request produced no answer. A redirect and a
// certificate that is not the expected one are named, because both are the
// endpoint not being the thing the operator wrote down rather than the service
// being down.
func httpFailure(target string, check domain.ServiceCheck, timeout time.Duration, err error, result *domain.ServiceCheckResult) string {
	words := err.Error()
	switch {
	// The guard's own words when it refused to follow one. Matching the
	// guard's sentence rather than the word "redirect" keeps a service whose
	// path happens to contain it out of this branch.
	case strings.Contains(words, "this server does not follow one"):
		result.NotProven = append(result.NotProven, "nothing about the service: a redirect is a second address nobody vetted, so it was not followed and nothing was read")
		return fmt.Sprintf("%s answered with a redirect, which this server does not follow: the endpoint that answers at this address is not the one this check describes", target)
	case strings.Contains(words, "certificate"), strings.Contains(words, "x509"):
		result.NotProven = append(result.NotProven, "nothing about the service: the connection was never trusted, so nothing was asked of it")
		return fmt.Sprintf("%s presented a certificate this check does not accept, so nothing was asked of it: %s", target, certificateWords(words))
	case errors.Is(err, syscall.ECONNREFUSED):
		return dialFailure(target, check.Port, timeout, err, result)
	case isTimeout(err), errors.Is(err, context.DeadlineExceeded):
		result.NotProven = append(result.NotProven, "nothing at all: no answer arrived, so this says nothing about the service or the host")
		return fmt.Sprintf("%s did not answer within %s", target, plainDuration(timeout))
	default:
		result.NotProven = append(result.NotProven, "nothing at all: no answer arrived, so this says nothing about the service or the host")
		return fmt.Sprintf("%s could not be asked: %s", target, networkWords(err))
	}
}

// certificateWords is the certificate complaint without the URL the client
// library puts in front of it, which is already in the record.
func certificateWords(words string) string {
	if _, rest, found := strings.Cut(words, ": "); found {
		return rest
	}
	return words
}

// networkWords is an error with the address it names left in and nothing else
// added. A credential never reaches one of these: nothing in this file puts a
// credential into a URL or an error.
func networkWords(err error) string {
	words := err.Error()
	if len(words) > 200 {
		words = words[:200]
	}
	return words
}

func isTimeout(err error) bool {
	var timeout net.Error
	return errors.As(err, &timeout) && timeout.Timeout()
}

// ---- small shared pieces ----

// finish stamps the reading with the moment it ended and the sentence a
// console shows. A result that reaches here without a code path having decided
// otherwise is unknown, which is the whole point of starting it there.
func finish(result domain.ServiceCheckResult, summary string) domain.ServiceCheckResult {
	result.Summary = summary
	result.FinishedAt = time.Now().UTC()
	if result.Outcome == domain.ServiceCheckUnknown && len(result.NotProven) == 0 {
		result.NotProven = append(result.NotProven, "nothing: no reading was taken")
	}
	return result
}

func accepts(statuses []int, status int) bool {
	for _, accepted := range statuses {
		if accepted == status {
			return true
		}
	}
	return false
}

func statusList(statuses []int) string {
	words := make([]string, 0, len(statuses))
	for _, status := range statuses {
		words = append(words, strconv.Itoa(status))
	}
	return strings.Join(words, ", ")
}

func isLiteral(address string) bool {
	_, err := netip.ParseAddr(strings.Trim(address, "[]"))
	return err == nil
}

func joinAddresses(addresses []netip.Addr) string {
	words := make([]string, 0, len(addresses))
	for _, address := range addresses {
		words = append(words, address.String())
	}
	return strings.Join(words, ", ")
}

// plainDuration writes a timeout the way the refusal reads best.
func plainDuration(d time.Duration) string {
	if d%time.Second == 0 {
		seconds := int(d / time.Second)
		if seconds == 1 {
			return "1 second"
		}
		return fmt.Sprintf("%d seconds", seconds)
	}
	return d.String()
}

// resolveTrust turns what a person wrote down into the check the outbound
// guard makes: the authority is read from the credential directory here, and
// the bytes go no further than the TLS configuration.
func (s *Server) resolveTrust(trust domain.ServiceCheckTrust) (tlsTrust, error) {
	resolved := tlsTrust{Mode: trust.Mode, Pin: trust.Pin, ServerName: trust.ServerName}
	if trust.Mode == trustCA {
		authority, err := s.credentials.pem(trust.CARef)
		if err != nil {
			return tlsTrust{}, err
		}
		resolved.CAPEM = authority
	}
	if trust.Mode == "" {
		// A check with no TLS still needs a client the guard will build, and
		// the configuration it carries is never used for a plain request.
		resolved.Mode = trustSystem
	}
	return resolved, nil
}

// ---- the bounds ----

// serviceCheckSlots is how many readings this server takes at once, and
// serviceCheckRuns keeps two readings of one check from overlapping. Both are
// of the process rather than of one Server value, because a process serves one
// KloudView and the thing being protected is the network and the database at
// the other end, not this server's bookkeeping.
var (
	serviceCheckSlots = newCheckSlots(domain.ServiceChecksAtOnce)
	serviceCheckRuns  = &checkKeys{holders: map[string]chan struct{}{}}
)

// checkSlots is a counting bound: hold waits for a slot or gives up when the
// reading's own timeout runs out.
type checkSlots struct{ slots chan struct{} }

func newCheckSlots(count int) *checkSlots {
	return &checkSlots{slots: make(chan struct{}, count)}
}

func (c *checkSlots) hold(ctx context.Context) (func(), bool) {
	select {
	case c.slots <- struct{}{}:
		return func() { <-c.slots }, true
	case <-ctx.Done():
		return func() {}, false
	}
}

// checkKeys lets one reading of each check run at a time. The entry for a
// check exists only while somebody holds or waits for it, so the map is
// bounded by the readings in flight rather than by how many checks a fleet
// has.
type checkKeys struct {
	mu      sync.Mutex
	holders map[string]chan struct{}
	waiting map[string]int
}

func (c *checkKeys) hold(ctx context.Context, key string) (func(), bool) {
	c.mu.Lock()
	if c.waiting == nil {
		c.waiting = map[string]int{}
	}
	holder, ok := c.holders[key]
	if !ok {
		holder = make(chan struct{}, 1)
		c.holders[key] = holder
	}
	c.waiting[key]++
	c.mu.Unlock()

	done := func() {
		c.mu.Lock()
		c.waiting[key]--
		if c.waiting[key] <= 0 {
			delete(c.waiting, key)
			delete(c.holders, key)
		}
		c.mu.Unlock()
	}
	select {
	case holder <- struct{}{}:
		return func() { <-holder; done() }, true
	case <-ctx.Done():
		done()
		return func() {}, false
	}
}
