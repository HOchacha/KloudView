package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// What one HTTP reading concludes. Every fake below runs on this machine and
// is started by the test that reads it; nothing here reaches a real host.
//
// The three outcomes are the point. A service that answered as asked is
// "answered". A service that answered something else is "not-as-expected".
// Everything that could not be read -- a timeout, a redirect, a certificate
// that is not the one expected, a body that ran past the limit -- is
// "unknown", and unknown is never a pass.

// The ordinary case, and the strongest an HTTP check gets: the status was
// accepted and the string the operator named was in what came back.
func TestAnHTTPCheckThatAnswersWithTheExpectedTextSaysSo(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/healthz" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok","queue":0}`))
	}))
	defer fake.Close()
	f := newCheckFixture(t, nil)
	check := f.declare(f.httpCheckOn(fake.URL, `"method":"GET","path":"/healthz","acceptStatus":[200],"bodyContains":"\"status\":\"ok\""`))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckAnswered {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if reading(result, "status") != "200" {
		t.Fatalf("readings = %+v", result.Readings)
	}
	// What a reading proves is written down beside it, and what it does not
	// prove is never empty: no check this server can make says a service is
	// well.
	if len(result.Proven) == 0 || len(result.NotProven) == 0 {
		t.Fatalf("proven = %v, not proven = %v", result.Proven, result.NotProven)
	}
	if result.FinishedAt.Before(result.StartedAt) || result.FinishedAt.IsZero() {
		t.Fatalf("read between %s and %s", result.StartedAt, result.FinishedAt)
	}
}

// The same status, without the string. This is the case a port check and a
// bare status check both call healthy and this one does not: a load balancer
// answering 200 from its own canned page is exactly this.
func TestAnHTTPCheckWithoutTheExpectedTextIsNotAnAnswer(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html>default backend</html>`))
	}))
	defer fake.Close()
	f := newCheckFixture(t, nil)
	check := f.declare(f.httpCheckOn(fake.URL, `"method":"GET","path":"/healthz","acceptStatus":[200],"bodyContains":"\"status\":\"ok\""`))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckNotAsExpected {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	// The expected text itself is in the record, because the operator has to
	// see what was looked for; the body is not, because a body is a customer's
	// data.
	if !strings.Contains(result.Summary, "status") {
		t.Fatalf("summary = %q", result.Summary)
	}
	if strings.Contains(fmt.Sprint(result), "default backend") {
		t.Fatalf("the result carried the body: %+v", result)
	}
}

// A service that answered 500 answered. It is not the answer asked for.
func TestAnHTTPCheckThatAnswersAnUnacceptedStatusIsNotAnAnswer(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "database down", http.StatusInternalServerError)
	}))
	defer fake.Close()
	f := newCheckFixture(t, nil)
	check := f.declare(f.httpCheckOn(fake.URL, `"method":"GET","path":"/healthz","acceptStatus":[200]`))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckNotAsExpected {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if reading(result, "status") != "500" {
		t.Fatalf("readings = %+v", result.Readings)
	}
}

// A redirect is a second address nobody vetted. It is not followed, and the
// reading concludes nothing rather than calling the 302 an answer.
func TestAnHTTPCheckDoesNotFollowARedirectAndConcludesNothing(t *testing.T) {
	var followed atomic.Int64
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed.Add(1)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	defer fake.Close()
	f := newCheckFixture(t, nil)
	check := f.declare(f.httpCheckOn(fake.URL, `"method":"GET","path":"/healthz","acceptStatus":[200],"bodyContains":"ok"`))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(strings.ToLower(result.Summary), "redirect") {
		t.Fatalf("summary = %q", result.Summary)
	}
	if followed.Load() != 0 {
		t.Fatalf("the redirect was followed %d times", followed.Load())
	}
}

// Silence is not success. A service that never answers is unknown, bounded by
// the timeout the declaration carries, and the record says how long it waited.
func TestAnHTTPCheckThatHangsPastItsTimeoutIsUnknown(t *testing.T) {
	release := make(chan struct{})
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer func() { close(release); fake.Close() }()
	f := newCheckFixture(t, nil)
	host, port := splitFakeAddress(t, fake.URL)
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"slow","kind":"http","address":%q,"port":%d,"timeoutSeconds":1,"http":{"method":"GET","path":"/healthz","acceptStatus":[200]}}`, f.nodeA, host, port))
	started := time.Now()
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if waited := time.Since(started); waited > 10*time.Second {
		t.Fatalf("a one-second check took %s", waited)
	}
	if !strings.Contains(result.Summary, "1 second") && !strings.Contains(strings.ToLower(result.Summary), "did not answer") {
		t.Fatalf("summary = %q", result.Summary)
	}
}

// A service that is slow and inside the bound answered. A recovering service
// is slow, and calling slow "down" would start a replacement server for a
// service that was coming back.
func TestAnHTTPCheckThatAnswersSlowlyButInTimeIsAnAnswer(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer fake.Close()
	f := newCheckFixture(t, nil)
	check := f.declare(f.httpCheckOn(fake.URL, `"method":"GET","path":"/healthz","acceptStatus":[200],"bodyContains":"ok"`))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckAnswered {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
}

// A body past the read limit, with the expected string beyond it. The honest
// answer is that the text may be there and this server did not read far
// enough, which is unknown and not a failure.
func TestAnHTTPBodyPastTheReadLimitIsUnknownRatherThanAFailure(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		filler := strings.Repeat("x", 8<<10)
		for range (domain.ServiceCheckBodyLimit / len(filler)) + 4 {
			_, _ = w.Write([]byte(filler))
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer fake.Close()
	f := newCheckFixture(t, nil)
	check := f.declare(f.httpCheckOn(fake.URL, `"method":"GET","path":"/healthz","acceptStatus":[200],"bodyContains":"\"status\":\"ok\""`))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(result.Summary, fmt.Sprint(domain.ServiceCheckBodyLimit)) {
		t.Fatalf("summary = %q, which does not name the limit it read to", result.Summary)
	}
}

// The same oversized body, with the expected string inside the part that is
// read. The text was found, so the reading stands.
func TestAnHTTPBodyPastTheLimitStillAnswersWhenTheTextIsInside(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
		filler := strings.Repeat("x", 8<<10)
		for range (domain.ServiceCheckBodyLimit / len(filler)) + 4 {
			_, _ = w.Write([]byte(filler))
		}
	}))
	defer fake.Close()
	f := newCheckFixture(t, nil)
	check := f.declare(f.httpCheckOn(fake.URL, `"method":"GET","path":"/healthz","acceptStatus":[200],"bodyContains":"\"status\":\"ok\""`))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckAnswered {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
}

// A connection that dies part way through the body. With a string expected,
// nothing can be concluded: the string may have been in the part that never
// arrived.
func TestAnHTTPBodyThatEndsEarlyIsUnknownWhenTextWasExpected(t *testing.T) {
	fake := startHalfAnswer(t, "HTTP/1.1 200 OK\r\nContent-Length: 64\r\n\r\n{\"status\":")
	f := newCheckFixture(t, nil)
	check := f.declare(f.httpCheckOn(fake, `"method":"GET","path":"/healthz","acceptStatus":[200],"bodyContains":"\"status\":\"ok\""`))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
}

// The same connection, with no string expected. The status line arrived, which
// is the whole of what was asked for, so it answered -- and the record says
// that a status on its own proves only that something at that address speaks
// HTTP.
func TestAnHTTPStatusIsAnAnswerEvenWhenTheBodyEndsEarly(t *testing.T) {
	fake := startHalfAnswer(t, "HTTP/1.1 200 OK\r\nContent-Length: 64\r\n\r\n{\"status\":")
	f := newCheckFixture(t, nil)
	check := f.declare(f.httpCheckOn(fake, `"method":"GET","path":"/healthz","acceptStatus":[200]`))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckAnswered {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(strings.Join(result.NotProven, " "), "body") {
		t.Fatalf("not proven = %v, which does not say the body was never read", result.NotProven)
	}
}

// A certificate that is not the one the declaration named. Nothing can be
// concluded about the service: this server never got far enough to ask it
// anything.
func TestAnHTTPCheckAgainstAWrongCertificateConcludesNothing(t *testing.T) {
	fake := startTLSFake(t, "service.example.invalid", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	other := startTLSFake(t, "service.example.invalid", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	f := newCheckFixture(t, map[string]string{"service-ca": string(other.CAPEM)})
	host, port := splitFakeAddress(t, fake.URL)
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"tls","kind":"http","address":%q,"port":%d,"timeoutSeconds":3,"http":{"method":"GET","path":"/healthz","acceptStatus":[200],"trust":{"mode":"ca","caRef":"service-ca","serverName":"service.example.invalid"}}}`, f.nodeA, host, port))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(strings.ToLower(result.Summary), "certificate") {
		t.Fatalf("summary = %q", result.Summary)
	}
}

// The same service through the authority that did sign it.
func TestAnHTTPCheckAgainstTheNamedAuthorityAnswers(t *testing.T) {
	fake := startTLSFake(t, "service.example.invalid", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	f := newCheckFixture(t, map[string]string{"service-ca": string(fake.CAPEM)})
	host, port := splitFakeAddress(t, fake.URL)
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"tls","kind":"http","address":%q,"port":%d,"timeoutSeconds":3,"http":{"method":"GET","path":"/healthz","acceptStatus":[200],"bodyContains":"ok","trust":{"mode":"ca","caRef":"service-ca","serverName":"service.example.invalid"}}}`, f.nodeA, host, port))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckAnswered {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	// A reading taken over a checked certificate says so, because the same
	// reading over plain HTTP proves much less.
	if !strings.Contains(strings.Join(result.Proven, " "), "certificate") {
		t.Fatalf("proven = %v", result.Proven)
	}
}

// A reading taken over plain HTTP says, every time, that nothing
// authenticated who answered. A bank's internal service often answers that
// way and refusing to check it would keep the gap off the screen, so it is
// checked and the record is honest about it.
func TestAnAnswerOverPlainHTTPSaysNothingAuthenticatedIt(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer fake.Close()
	f := newCheckFixture(t, nil)
	check := f.declare(f.httpCheckOn(fake.URL, `"method":"GET","path":"/healthz","acceptStatus":[200],"bodyContains":"ok"`))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckAnswered {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(strings.Join(result.NotProven, " "), "authenticated") {
		t.Fatalf("not proven = %v", result.NotProven)
	}
}

// ---- helpers ----

// reading is one named value from a result.
func reading(result domain.ServiceCheckResult, name string) string {
	for _, read := range result.Readings {
		if read.Name == name {
			return read.Value
		}
	}
	return ""
}

// A redirect to an address the rules refuse. The redirect is not followed at
// all, so the refused address is never dialled: this server following no
// redirect is the first line here, and the address rules are the second.
func TestARedirectToARefusedAddressIsNeverDialled(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer fake.Close()
	f := newCheckFixture(t, nil)
	check := f.declare(f.httpCheckOn(fake.URL, `"method":"GET","path":"/healthz","acceptStatus":[200]`))
	result := f.run(check.ID)
	if result.Outcome != domain.ServiceCheckUnknown {
		t.Fatalf("outcome = %s: %s", result.Outcome, result.Summary)
	}
	if !strings.Contains(strings.ToLower(result.Summary), "redirect") {
		t.Fatalf("summary = %q", result.Summary)
	}
	// Nothing in the reading names the address it was sent to: this server did
	// not go there, and does not report it as somewhere it might.
	if strings.Contains(fmt.Sprint(result), "169.254.169.254") {
		t.Fatalf("the reading carries the address it was redirected to: %+v", result)
	}
}
