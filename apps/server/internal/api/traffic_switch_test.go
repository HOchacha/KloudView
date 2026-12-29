package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// What an operator can do with a traffic switch, and the one thing this whole
// item exists for: a switch that was accepted and did nothing comes out as
// exactly that, and never as a success.

// fakeWebhook is the far end of a traffic switch's webhook, recording what
// arrived so a test can prove what did and did not travel in it.
type fakeWebhook struct {
	mu       sync.Mutex
	requests int
	method   string
	headers  http.Header
	body     string
	// status is what it answers with, and reply the body it answers with.
	status int
	reply  string
	// redirect, when set, is answered instead, which this server must not
	// follow.
	redirect string
	// delay is how long it waits before answering. Past the switch's timeout it
	// is a far end that hangs; inside it, one that answers late.
	delay time.Duration
	// silent takes the request and closes the connection without answering,
	// which is a far end that received it, may have acted on it, and died. It
	// is counted in requests like any other: what arrived, arrived.
	silent bool
}

func (f *fakeWebhook) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := make([]byte, 64<<10)
		read, _ := r.Body.Read(body)
		f.mu.Lock()
		f.requests++
		f.method, f.headers, f.body = r.Method, r.Header.Clone(), string(body[:read])
		delay, status, reply, redirect, silent := f.delay, f.status, f.reply, f.redirect, f.silent
		f.mu.Unlock()
		if delay > 0 {
			time.Sleep(delay)
		}
		if silent {
			// Hijacked and closed: no status line ever reaches the client.
			if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
				_ = conn.Close()
			}
			return
		}
		if redirect != "" {
			http.Redirect(w, r, redirect, http.StatusFound)
			return
		}
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	})
}

func (f *fakeWebhook) seen() (int, http.Header, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests, f.headers, f.body
}

// The secrets a test writes into the credential directory. Every test that
// renders a switch greps its output for both.
const (
	testTSIGSecret  = fakeTSIGSecret
	testWebhookTokn = "Bearer wh0-m0ved-the-traffic"
)

// trafficFixture is a protection group with a credential directory, a DNS
// server of its own and a webhook of its own.
type trafficFixture struct {
	*protectionFixture
	groupID string
	dns     *fakeDNS
	hook    *fakeWebhook
	// hookURL is the same far end over plain http, for the switches that carry
	// no credential. One that carries a credential is refused over http, so
	// hookTLS is the endpoint most of these tests use.
	hookURL string
	hookTLS *tlsFake
}

func newTrafficFixture(t *testing.T, records map[string]string, ttl int) *trafficFixture {
	t.Helper()
	base := newProtectionFixture(t)
	// The guard as every other outbound test uses it: the real rules, plus the
	// loopback the fakes a test starts listen on.
	base.server.outbound = loopbackGuard()
	base.server.credentials = credentialDir(t, map[string]string{
		"tsig-core":    "algorithm = hmac-sha256\nkeyName = " + fakeTSIGName + "\nsecret = " + testTSIGSecret + "\n",
		"switch-token": "token = " + testWebhookTokn + "\n",
	})
	hook := &fakeWebhook{}
	server := httptest.NewServer(hook.handler())
	t.Cleanup(server.Close)
	f := &trafficFixture{
		protectionFixture: base,
		groupID:           base.create(base.coreGroup()).ID,
		dns:               startFakeDNS(t, records, ttl),
		hook:              hook,
		hookURL:           server.URL + "/switch",
		hookTLS:           startTLSFake(t, "switch.example.invalid", hook.handler()),
	}
	return f
}

// writeCredential puts another file in the directory this fixture reads.
func (f *trafficFixture) writeCredential(name, body string, mode os.FileMode) {
	f.t.Helper()
	path := filepath.Join(f.server.credentials.dir, name)
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		f.t.Fatal(err)
	}
	// WriteFile leaves an existing file's mode alone, and a loose mode is the
	// whole point of the tests that call this.
	if err := os.Chmod(path, mode); err != nil {
		f.t.Fatal(err)
	}
}

func (f *trafficFixture) path(suffix string) string {
	return "/api/v1/protection-groups/" + f.groupID + "/traffic-switch" + suffix
}

// dnsSwitch is a switch that moves one name, checked at the fake itself.
func (f *trafficFixture) dnsSwitch() string {
	return fmt.Sprintf(`{"dns":{"server":%q,"zone":"example.com","tsigRef":"tsig-core",
		"records":[{"name":"core.example.com","type":"A","value":"203.0.113.10","ttl":30}],
		"resolvers":[%q],"timeoutSeconds":2}}`, f.dns.Addr, f.dns.Addr)
}

// webhookSwitch is a switch that only calls a webhook. It carries a credential,
// so it names an https endpoint: a token over plain http is refused when the
// switch is saved. extra is written in front of the headers, for a test that
// needs a field of its own.
func (f *trafficFixture) webhookSwitch(extra ...string) string {
	return fmt.Sprintf(`{"webhook":{"method":"POST","url":%q,"trustMode":"pin","pin":%q,%s
		"headers":[{"name":"Authorization","credentialRef":"switch-token","field":"token"}],
		"bodyTemplate":"{\"group\":\"{{group.name}}\",\"to\":\"{{recoverySite}}\",\"records\":{{json.records}}}"}}`,
		f.hookTLS.URL+"/switch", f.hookTLS.Pin, strings.Join(extra, ""))
}

func (f *trafficFixture) save(body string) trafficSwitchBody {
	f.t.Helper()
	got := f.call(http.MethodPut, f.path(""), body)
	if got.Code != http.StatusCreated && got.Code != http.StatusOK {
		f.t.Fatalf("save switch = %d %s", got.Code, got.Body.String())
	}
	var saved trafficSwitchBody
	if err := json.Unmarshal(got.Body.Bytes(), &saved); err != nil {
		f.t.Fatal(err)
	}
	return saved
}

func (f *trafficFixture) switchNow() domain.TrafficSwitchAttempt {
	f.t.Helper()
	got := f.call(http.MethodPost, f.path("/switch"), "")
	if got.Code != http.StatusOK {
		f.t.Fatalf("switch = %d %s", got.Code, got.Body.String())
	}
	var attempt domain.TrafficSwitchAttempt
	if err := json.Unmarshal(got.Body.Bytes(), &attempt); err != nil {
		f.t.Fatal(err)
	}
	return attempt
}

// An operator writes a switch down, reads it back, and takes it away. What
// comes back names every credential and says whether this server can read it,
// and holds nothing any of them contains.
func TestATrafficSwitchIsWrittenDownReadBackAndRemoved(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 30)
	saved := f.save(f.dnsSwitch())
	if saved.DNS == nil || saved.DNS.Zone != "example.com." || len(saved.DNS.Records) != 1 {
		t.Fatalf("saved = %+v", saved.TrafficSwitch)
	}
	if saved.DNS.Records[0].Name != "core.example.com." {
		t.Fatalf("the record was saved as %q, want a fully qualified name", saved.DNS.Records[0].Name)
	}
	if len(saved.Credentials) != 1 || saved.Credentials[0].Ref != "tsig-core" || !saved.Credentials[0].Resolves {
		t.Fatalf("credentials = %+v", saved.Credentials)
	}

	read := f.call(http.MethodGet, f.path(""), "")
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), "tsig-core") {
		t.Fatalf("read = %d %s", read.Code, read.Body.String())
	}
	if strings.Contains(read.Body.String(), testTSIGSecret) {
		t.Fatal("the read-back carries the TSIG secret")
	}

	if got := f.call(http.MethodDelete, f.path(""), ""); got.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", got.Code, got.Body.String())
	}
	if got := f.call(http.MethodGet, f.path(""), ""); got.Code != http.StatusNotFound {
		t.Fatalf("after the delete the switch reads as %d", got.Code)
	}
}

// The whole point. The DNS server answers NOERROR and keeps answering the old
// address; this is not a switch that worked, and the record says so in those
// words.
func TestAnUpdateThatWasAcceptedAndChangedNothingIsNotASuccess(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
	f.dns.apply = false
	f.save(f.dnsSwitch())

	attempt := f.switchNow()
	if !attempt.DNS.Accepted || attempt.DNS.Rcode != "NOERROR" {
		t.Fatalf("the fake did not accept the update: %+v", attempt.DNS)
	}
	if attempt.Outcome != domain.TrafficDidNotTakeEffect {
		t.Fatalf("outcome = %s, want %s\nsummary: %s", attempt.Outcome, domain.TrafficDidNotTakeEffect, attempt.Summary)
	}
	want := "the update was accepted and core.example.com still answers with 192.0.2.5, not 203.0.113.10"
	if !strings.Contains(attempt.Summary, want) {
		t.Fatalf("summary = %q, want it to contain %q", attempt.Summary, want)
	}
}

// And the opposite: a name that answers with what was asked for, at every
// declared resolver, is a switch that took effect.
func TestASwitchThatMovedTheNameTookEffect(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
	f.save(f.dnsSwitch())

	attempt := f.switchNow()
	if attempt.Outcome != domain.TrafficTookEffect {
		t.Fatalf("outcome = %s, want %s\nsummary: %s", attempt.Outcome, domain.TrafficTookEffect, attempt.Summary)
	}
	if len(attempt.DNS.Records) != 1 || len(attempt.DNS.Records[0].Observations) != 1 {
		t.Fatalf("records = %+v", attempt.DNS.Records)
	}
	if !attempt.DNS.Records[0].Observations[0].Agrees {
		t.Fatalf("observation = %+v", attempt.DNS.Records[0].Observations[0])
	}
}

// How long clients may keep the old address is the TTL the record carried
// before the update, and the record says so in words an operator can act on.
func TestTheOldTTLIsReadBeforeTheUpdateAndStatedInWords(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 120)
	f.save(f.dnsSwitch())

	record := f.switchNow().DNS.Records[0]
	if !record.OldTTLKnown || record.OldTTLSeconds != 120 {
		t.Fatalf("old TTL = %+v, want 120 seconds read before the update", record)
	}
	if len(record.OldValues) != 1 || record.OldValues[0] != "192.0.2.5" {
		t.Fatalf("old values = %v", record.OldValues)
	}
	if !strings.Contains(record.OldTTLSummary, "up to 2 minutes") || !strings.Contains(record.OldTTLSummary, "before the update") {
		t.Fatalf("old TTL summary = %q", record.OldTTLSummary)
	}
	// The new TTL is 30 and must never be offered as the answer to how long
	// clients keep the old address.
	if strings.Contains(record.OldTTLSummary, "30") {
		t.Fatalf("the summary offers the new TTL as the old one: %q", record.OldTTLSummary)
	}
}

// A name that did not resolve before the update has no old TTL, and saying so
// is the answer. Offering the new one would be a number that means nothing.
func TestANameThatDidNotResolveBeforeTheUpdateHasNoOldTTL(t *testing.T) {
	f := newTrafficFixture(t, nil, 0)
	f.save(f.dnsSwitch())

	record := f.switchNow().DNS.Records[0]
	if record.OldTTLKnown || record.OldTTLSeconds != 0 || len(record.OldValues) != 0 {
		t.Fatalf("record = %+v, want no old TTL at all", record)
	}
	if !strings.Contains(record.OldTTLSummary, "unknown") {
		t.Fatalf("old TTL summary = %q, want it to say unknown", record.OldTTLSummary)
	}
}

// While the old TTL is still running a resolver may be answering from what it
// cached before the update, so the same answer is unknown rather than proof,
// and it says how much of the window is left.
func TestAnAnswerInsideTheOldTTLIsUnknownRatherThanProofTheSwitchFailed(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 600)
	f.dns.apply = false
	f.save(f.dnsSwitch())

	attempt := f.switchNow()
	if attempt.Outcome != domain.TrafficUnknown {
		t.Fatalf("outcome = %s, want unknown while the old TTL is still running\nsummary: %s", attempt.Outcome, attempt.Summary)
	}
	if !strings.Contains(attempt.Summary, "look again") {
		t.Fatalf("summary = %q, want it to say to look again", attempt.Summary)
	}
}

// A webhook that answered 200 has received a request and proven nothing. A
// group whose switch is a webhook and nothing else can never read as having
// taken effect, and the sentence says why.
func TestAnAcceptedWebhookIsNeverProofThatTrafficMoved(t *testing.T) {
	f := newTrafficFixture(t, nil, 0)
	f.save(f.webhookSwitch())

	attempt := f.switchNow()
	if attempt.Webhook == nil || !attempt.Webhook.Accepted || attempt.Webhook.StatusCode != 200 {
		t.Fatalf("webhook = %+v", attempt.Webhook)
	}
	if attempt.Outcome != domain.TrafficUnknown {
		t.Fatalf("outcome = %s, want unknown: an accepted request is never proof", attempt.Outcome)
	}
	if !strings.Contains(attempt.Summary, "says nothing about whether traffic moved") {
		t.Fatalf("summary = %q", attempt.Summary)
	}

	// The request itself: the method and body written down, and the header
	// value read out of the credential directory.
	requests, headers, body := f.hook.seen()
	if requests != 1 || headers.Get("Authorization") != testWebhookTokn {
		t.Fatalf("the webhook saw %d requests with Authorization %q", requests, headers.Get("Authorization"))
	}
	if !json.Valid([]byte(body)) || !strings.Contains(body, `"group":"Core banking"`) || !strings.Contains(body, `"to":"Busan DR"`) {
		t.Fatalf("body = %s", body)
	}
}

// Every way a webhook fails, and what each comes out as. None of them is a
// switch that worked.
func TestAWebhookThatFailsIsReportedAndNeverReadAsSuccess(t *testing.T) {
	t.Run("a 500 with a body says what the body said", func(t *testing.T) {
		f := newTrafficFixture(t, nil, 0)
		f.hook.status, f.hook.reply = http.StatusInternalServerError, "the load balancer is not reachable"
		f.save(f.webhookSwitch())
		attempt := f.switchNow()
		if attempt.Webhook.Accepted || attempt.Outcome != domain.TrafficDidNotTakeEffect {
			t.Fatalf("attempt = %+v", attempt)
		}
		if !strings.Contains(attempt.Webhook.Problem, "the load balancer is not reachable") {
			t.Fatalf("problem = %q", attempt.Webhook.Problem)
		}
	})

	t.Run("a redirect is not followed", func(t *testing.T) {
		f := newTrafficFixture(t, nil, 0)
		f.hook.redirect = "http://192.0.2.1/elsewhere"
		f.save(f.webhookSwitch())
		attempt := f.switchNow()
		if attempt.Webhook.Accepted {
			t.Fatalf("a redirect was read as acceptance: %+v", attempt.Webhook)
		}
		if !strings.Contains(attempt.Webhook.Problem, "redirect") {
			t.Fatalf("problem = %q, which does not say a redirect was refused", attempt.Webhook.Problem)
		}
	})

	t.Run("a wrong certificate is refused", func(t *testing.T) {
		f := newTrafficFixture(t, nil, 0)
		hook := &fakeWebhook{}
		wanted := startTLSFake(t, "switch.example.invalid", hook.handler())
		other := startTLSFake(t, "switch.example.invalid", http.NotFoundHandler())
		f.save(fmt.Sprintf(`{"webhook":{"method":"POST","url":%q,"trustMode":"pin","pin":%q}}`, wanted.URL+"/switch", other.Pin))
		attempt := f.switchNow()
		if attempt.Webhook.Accepted {
			t.Fatalf("a webhook presenting the wrong certificate was accepted: %+v", attempt.Webhook)
		}
		if requests, _, _ := hook.seen(); requests != 0 {
			t.Fatalf("the request was sent to an endpoint whose certificate was wrong")
		}
		// The same endpoint, with its own pin, is reached.
		f.save(fmt.Sprintf(`{"webhook":{"method":"POST","url":%q,"trustMode":"pin","pin":%q}}`, wanted.URL+"/switch", wanted.Pin))
		if attempt := f.switchNow(); !attempt.Webhook.Accepted {
			t.Fatalf("the pinned certificate was refused: %+v", attempt.Webhook)
		}
	})

	t.Run("a webhook that hangs is a failure and not a wait", func(t *testing.T) {
		f := newTrafficFixture(t, nil, 0)
		f.hook.delay = 3 * time.Second
		f.save(f.webhookSwitch(`"timeoutSeconds":1,`))
		started := time.Now()
		attempt := f.switchNow()
		if attempt.Webhook.Accepted {
			t.Fatalf("a webhook that did not answer in time was accepted: %+v", attempt.Webhook)
		}
		if waited := time.Since(started); waited > 3*time.Second {
			t.Fatalf("the switch waited %s, past the timeout it was given", waited)
		}
	})

	// A switch with both halves where the webhook was accepted and the DNS
	// update changed nothing: the whole is unknown, because an accepted
	// webhook may have moved traffic and nothing here can see whether it did.
	// What the operator reads is the sentence about the name.
	t.Run("an accepted webhook does not soften a name that did not move", func(t *testing.T) {
		f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
		f.dns.apply = false
		f.save(fmt.Sprintf(`{"webhook":{"method":"POST","url":%q,"trustMode":"system"},
			"dns":{"server":%q,"zone":"example.com","tsigRef":"tsig-core",
			"records":[{"name":"core.example.com","type":"A","value":"203.0.113.10","ttl":30}],
			"resolvers":[%q],"timeoutSeconds":2}}`, f.hookURL, f.dns.Addr, f.dns.Addr))
		attempt := f.switchNow()
		if !attempt.Webhook.Accepted {
			t.Fatalf("webhook = %+v", attempt.Webhook)
		}
		if attempt.Outcome != domain.TrafficUnknown {
			t.Fatalf("outcome = %s, want unknown: one half is proven not to have worked and the other cannot be seen\nsummary: %s", attempt.Outcome, attempt.Summary)
		}
		if attempt.DNS.Outcome() != domain.TrafficDidNotTakeEffect {
			t.Fatalf("the DNS half reads as %s, want did-not-take-effect", attempt.DNS.Outcome())
		}
		if !strings.Contains(attempt.Summary, "still answers with 192.0.2.5") {
			t.Fatalf("summary = %q, want the sentence about the name that did not move", attempt.Summary)
		}
	})
}

// A credential that is missing or loosely owned refuses the switch before
// anything is sent, so there is no half-switch to unpick.
func TestEveryCredentialIsReadBeforeAnythingIsSent(t *testing.T) {
	t.Run("a missing TSIG key refuses the save", func(t *testing.T) {
		f := newTrafficFixture(t, nil, 0)
		body := strings.Replace(f.dnsSwitch(), `"tsigRef":"tsig-core"`, `"tsigRef":"tsig-busan"`, 1)
		got := f.call(http.MethodPut, f.path(""), body)
		if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "tsig-busan") {
			t.Fatalf("save = %d %s", got.Code, got.Body.String())
		}
	})

	t.Run("a certificate authority that is not there refuses the save", func(t *testing.T) {
		f := newTrafficFixture(t, nil, 0)
		got := f.call(http.MethodPut, f.path(""),
			`{"webhook":{"method":"POST","url":"https://switch.example.invalid/","trustMode":"ca","caRef":"switch-ca"}}`)
		if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "switch-ca") {
			t.Fatalf("save = %d %s", got.Code, got.Body.String())
		}
	})

	t.Run("a certificate authority that disappears refuses before the DNS half is sent", func(t *testing.T) {
		f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
		hook := startTLSFake(t, "switch.example.invalid", http.NotFoundHandler())
		f.writeCredential("switch-ca", string(hook.CAPEM), 0o600)
		f.save(fmt.Sprintf(`{"webhook":{"method":"POST","url":%q,"trustMode":"ca","caRef":"switch-ca","serverName":"switch.example.invalid"},
			"dns":{"server":%q,"zone":"example.com","tsigRef":"tsig-core",
			  "records":[{"name":"core.example.com","type":"A","value":"203.0.113.10","ttl":30}],
			  "resolvers":[%q],"timeoutSeconds":2}}`, hook.URL+"/switch", f.dns.Addr, f.dns.Addr))
		if err := os.Remove(filepath.Join(f.server.credentials.dir, "switch-ca")); err != nil {
			t.Fatal(err)
		}
		if got := f.call(http.MethodPost, f.path("/switch"), ""); got.Code != http.StatusBadRequest {
			t.Fatalf("switch = %d %s", got.Code, got.Body.String())
		}
		if f.dns.updateCount() != 0 {
			t.Fatal("the DNS half went out although the webhook half could not have been sent")
		}
	})

	t.Run("a credential that disappears after the save refuses the switch", func(t *testing.T) {
		f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
		f.save(f.dnsSwitch())
		if err := os.Remove(filepath.Join(f.server.credentials.dir, "tsig-core")); err != nil {
			t.Fatal(err)
		}
		got := f.call(http.MethodPost, f.path("/switch"), "")
		if got.Code != http.StatusBadRequest {
			t.Fatalf("switch = %d %s", got.Code, got.Body.String())
		}
		if f.dns.updateCount() != 0 {
			t.Fatal("an update was sent although a credential could not be read")
		}
		if f.dns.answers("core.example.com.", "A")[0] != "192.0.2.5" {
			t.Fatal("the record moved although the switch was refused")
		}
	})

	t.Run("a loosely owned credential refuses the switch and says which mode", func(t *testing.T) {
		f := newTrafficFixture(t, nil, 0)
		f.save(f.webhookSwitch())
		f.writeCredential("switch-token", "token = "+testWebhookTokn+"\n", 0o644)
		got := f.call(http.MethodPost, f.path("/switch"), "")
		if got.Code != http.StatusBadRequest {
			t.Fatalf("switch = %d %s", got.Code, got.Body.String())
		}
		if !strings.Contains(got.Body.String(), "0644") || !strings.Contains(got.Body.String(), "can read it") {
			t.Fatalf("refusal = %s", got.Body.String())
		}
		if requests, _, _ := f.hook.seen(); requests != 0 {
			t.Fatal("the webhook was called with a credential this server refused to read")
		}
	})
}

// Nothing a switch produces carries a secret: not the answer, not the stored
// record, not the audit log, and not the error of any failure above.
func TestNothingASwitchProducesCarriesATSIGSecretOrAWebhookToken(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 60)
	both := fmt.Sprintf(`{"note":"the Seoul row moves to Busan",
		"webhook":{"method":"POST","url":%q,"trustMode":"pin","pin":%q,
		  "headers":[{"name":"Authorization","credentialRef":"switch-token","field":"token"}],
		  "bodyTemplate":"{\"message\":\"{{message}}\"}"},
		"dns":{"server":%q,"zone":"example.com","tsigRef":"tsig-core",
		  "records":[{"name":"core.example.com","type":"A","value":"203.0.113.10","ttl":30}],
		  "resolvers":[%q],"timeoutSeconds":2}}`, f.hookTLS.URL+"/switch", f.hookTLS.Pin, f.dns.Addr, f.dns.Addr)

	rendered := []string{}
	collect := func(label string, got *httptest.ResponseRecorder) {
		rendered = append(rendered, label+": "+got.Body.String())
	}
	collect("save", f.call(http.MethodPut, f.path(""), both))
	collect("read", f.call(http.MethodGet, f.path(""), ""))
	collect("switch", f.call(http.MethodPost, f.path("/switch"), ""))
	collect("observe", f.call(http.MethodPost, f.path("/observe"), ""))

	// And every failure, each of which has its own error text.
	f.dns.badMAC = true
	collect("bad tsig mac", f.call(http.MethodPost, f.path("/observe"), ""))
	f.dns.stop()
	collect("dead dns server", f.call(http.MethodPost, f.path("/observe"), ""))
	f.writeCredential("tsig-core", "algorithm = hmac-sha256\nkeyName = "+fakeTSIGName+"\nsecret = "+testTSIGSecret+"\n", 0o646)
	collect("loose credential", f.call(http.MethodPost, f.path("/switch"), ""))
	collect("read with a loose credential", f.call(http.MethodGet, f.path(""), ""))

	// The whole audit log, and the whole saved state, which is what a backup
	// and a recovery-site copy carry.
	collect("audit", f.call(http.MethodGet, "/api/v1/audit-events?limit=200", ""))
	state, err := f.memory.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	rendered = append(rendered, "state: "+string(state))
	// The alerting export is the one export that takes secrets out on purpose,
	// and a traffic switch must not ride it.
	collect("configuration export", f.call(http.MethodGet, "/api/v1/alert-config?secrets=include", ""))

	for _, secret := range []string{testTSIGSecret, testWebhookTokn, "wh0-m0ved-the-traffic"} {
		for _, output := range rendered {
			if strings.Contains(output, secret) {
				label, _, _ := strings.Cut(output, ":")
				t.Fatalf("%s carries a secret (%s)", label, secret)
			}
		}
	}
	// And a check on the check: the output really does hold the switch, so the
	// grep above is looking at something.
	if !strings.Contains(strings.Join(rendered, "\n"), "tsig-core") {
		t.Fatal("nothing in the output names the switch, so the grep proved nothing")
	}
}

// The attempt is written down, open, before a single byte leaves this server.
// That order is what makes a lost answer settleable from outside.
func TestTheAttemptIsOpenBeforeTheUpdateIsSent(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
	f.save(f.dnsSwitch())
	var openAtTheInstant bool
	f.dns.onUpdate = func() {
		_, openAtTheInstant = f.memory.OpenTrafficSwitchAttempt(f.groupID)
	}
	f.switchNow()
	if !openAtTheInstant {
		t.Fatal("the update was sent with no open attempt recorded; a server that stopped here would leave nothing behind")
	}
}

// Two switches asked for at once send one update between them. The attempt is
// opened and checked for in one step in the store, so neither request can get
// past a check the other has not yet written.
func TestTwoSwitchesAskedForAtOnceSendOneUpdate(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
	// Slow enough that both requests are inside the switch at the same time.
	f.dns.delay = 150 * time.Millisecond
	f.save(f.dnsSwitch())

	codes := make(chan int, 2)
	var waiting sync.WaitGroup
	for i := 0; i < 2; i++ {
		waiting.Add(1)
		go func() {
			defer waiting.Done()
			codes <- f.as("admin", http.MethodPost, f.path("/switch"), "").Code
		}()
	}
	waiting.Wait()
	close(codes)
	seen := map[int]int{}
	for code := range codes {
		seen[code]++
	}
	if seen[http.StatusOK] != 1 || seen[http.StatusConflict] != 1 {
		t.Fatalf("the two requests answered %v, want one 200 and one 409", seen)
	}
	if f.dns.updateCount() != 1 {
		t.Fatalf("the fake saw %d updates, want exactly one", f.dns.updateCount())
	}
}

// A switch whose answer was lost is settled by looking from outside, and never
// by sending the update again. This is the state a power cut leaves: the
// attempt is open, the update may or may not have arrived.
func TestASwitchWhoseAnswerWasLostIsSettledByLookingAndNotBySendingAgain(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
	f.save(f.dnsSwitch())

	// The first half of a switch: the attempt opened, the update sent and
	// applied. Then the server stops, which is where the answer is lost.
	record, _ := f.memory.TrafficSwitch(f.groupID)
	opened := f.memory.PutTrafficSwitchAttempt(domain.TrafficSwitchAttempt{
		ID: "ts-lost", GroupID: f.groupID, StartedAt: time.Now().UTC().Add(-time.Minute),
		Outcome: domain.TrafficUnknown, StartedBy: "admin",
		DNS: &domain.TrafficDNSResult{Server: record.DNS.Server, Zone: record.DNS.Zone, Records: []domain.TrafficRecordResult{{
			Name: "core.example.com.", Type: "A", Value: "203.0.113.10", TTL: 30,
			OldValues: []string{"192.0.2.5"}, OldTTLKnown: true, OldTTLSeconds: 0, OldTTLFromZone: true,
		}}},
	})
	if _, err := f.server.trafficExchange(record).update(f.t.Context(), record.DNS.Server, *record.DNS, testKey()); err != nil {
		t.Fatal(err)
	}
	if f.dns.updateCount() != 1 {
		t.Fatalf("the fake saw %d updates before the restart", f.dns.updateCount())
	}

	// The restart: a new server built from what was saved, holding no memory of
	// the request that was in flight.
	state, err := f.memory.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, state, 0o600); err != nil {
		t.Fatal(err)
	}
	restored, err := store.NewPersistent(path)
	if err != nil {
		t.Fatal(err)
	}
	restarted := New(restored, "test-token", "")
	restarted.outbound = loopbackGuard()
	restarted.credentials = f.server.credentials

	if open, ok := restored.OpenTrafficSwitchAttempt(f.groupID); !ok || open.ID != opened.ID {
		t.Fatalf("the restarted server does not see the attempt that was in flight: %+v %v", open, ok)
	}
	// Starting another switch is refused: the first may already have changed
	// the zone, and a second update differs from the first only in that nobody
	// knows whether the first arrived.
	request := httptest.NewRequest(http.MethodPost, f.path("/switch"), strings.NewReader(""))
	request.Header.Set("X-KloudView-Subject", "admin")
	refusal := httptest.NewRecorder()
	restarted.Handler().ServeHTTP(refusal, request)
	if refusal.Code != http.StatusConflict {
		t.Fatalf("a second switch over an open attempt = %d %s", refusal.Code, refusal.Body.String())
	}
	if f.dns.updateCount() != 1 {
		t.Fatalf("a second update was sent: the fake has seen %d", f.dns.updateCount())
	}

	// Looking from outside settles it, with no update sent.
	look := httptest.NewRequest(http.MethodPost, f.path("/observe"), strings.NewReader(""))
	look.Header.Set("X-KloudView-Subject", "admin")
	settled := httptest.NewRecorder()
	restarted.Handler().ServeHTTP(settled, look)
	if settled.Code != http.StatusOK {
		t.Fatalf("observe = %d %s", settled.Code, settled.Body.String())
	}
	var attempt domain.TrafficSwitchAttempt
	if err := json.Unmarshal(settled.Body.Bytes(), &attempt); err != nil {
		t.Fatal(err)
	}
	if attempt.ID != opened.ID || attempt.Open() || !attempt.SettledFromOutside {
		t.Fatalf("the attempt was settled as %+v", attempt)
	}
	if attempt.Outcome != domain.TrafficTookEffect {
		t.Fatalf("outcome = %s, want took-effect: the name answers with the new address\nsummary: %s", attempt.Outcome, attempt.Summary)
	}
	if f.dns.updateCount() != 1 {
		t.Fatalf("settling sent the update again: the fake has seen %d", f.dns.updateCount())
	}
}

// A resolver that cannot be reached makes the outcome unknown, however happy
// the DNS server was about the update.
func TestAResolverThatCannotBeReachedMakesTheOutcomeUnknown(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
	// A second resolver nothing listens on. The first agrees; one silence is
	// enough to make the whole thing unknown.
	dead := startFakeDNS(t, nil, 0)
	dead.stop()
	body := strings.Replace(f.dnsSwitch(), fmt.Sprintf(`"resolvers":[%q]`, f.dns.Addr),
		fmt.Sprintf(`"resolvers":[%q,%q]`, f.dns.Addr, dead.Addr), 1)
	f.save(body)

	attempt := f.switchNow()
	if attempt.Outcome != domain.TrafficUnknown {
		t.Fatalf("outcome = %s, want unknown when a declared resolver did not answer\nsummary: %s", attempt.Outcome, attempt.Summary)
	}
	observations := attempt.DNS.Records[0].Observations
	if len(observations) != 2 || observations[0].Outcome() != domain.TrafficTookEffect || observations[1].Problem == "" {
		t.Fatalf("observations = %+v", observations)
	}
}

// Every address this switch would make this server dial goes through the same
// rules as every other call, when it is written down and not only when it is
// sent.
func TestTheAddressRulesApplyToTheWebhookURLTheDNSServerAndEveryResolver(t *testing.T) {
	f := newTrafficFixture(t, nil, 0)
	// A resolver that would reach this server's own cloud metadata service,
	// written as a name so that the rules have to be read on what it resolves
	// to rather than on what was typed.
	f.server.outbound = outboundGuard{
		allowForTest: loopbackGuard().allowForTest,
		resolve: fixedResolver(map[string][]string{
			"resolver.example.invalid": {"169.254.169.254"},
			"hook.example.invalid":     {"100.100.100.200"},
		}),
	}
	for _, row := range []struct{ what, body, rule string }{
		{
			"the webhook URL",
			`{"webhook":{"method":"POST","url":"https://hook.example.invalid/switch","trustMode":"system"}}`,
			"carrier-grade NAT",
		},
		{
			"the DNS server",
			`{"dns":{"server":"169.254.169.254","zone":"example.com","tsigRef":"tsig-core",
			  "records":[{"name":"core.example.com","type":"A","value":"203.0.113.10","ttl":30}],
			  "resolvers":["192.0.2.53"]}}`,
			"link-local",
		},
		{
			"a declared resolver",
			`{"dns":{"server":"192.0.2.53","zone":"example.com","tsigRef":"tsig-core",
			  "records":[{"name":"core.example.com","type":"A","value":"203.0.113.10","ttl":30}],
			  "resolvers":["resolver.example.invalid"]}}`,
			"link-local",
		},
	} {
		got := f.call(http.MethodPut, f.path(""), row.body)
		if got.Code != http.StatusBadRequest {
			t.Fatalf("%s: save = %d %s", row.what, got.Code, got.Body.String())
		}
		if !strings.Contains(got.Body.String(), row.rule) {
			t.Fatalf("%s: refusal %s does not name the %s rule", row.what, got.Body.String(), row.rule)
		}
	}
}

// A body template is reviewed when the switch is saved, because one that only
// fails when it is sent fails on a disaster day.
func TestABodyTemplateIsCheckedWhenTheSwitchIsSaved(t *testing.T) {
	f := newTrafficFixture(t, nil, 0)
	for _, row := range []struct{ what, template, says string }{
		{"an unknown variable", `{"text":"{{alert.name}}"}`, "unknown variable"},
		{"a template that is not JSON", `{"text":"{{group.name}}"`, "valid JSON"},
		{"a raw subtree in a string", `{"text":"{{json.records}}"}`, "valid JSON"},
	} {
		body := fmt.Sprintf(`{"webhook":{"method":"POST","url":%q,"trustMode":"system","bodyTemplate":%q}}`, f.hookURL, row.template)
		got := f.call(http.MethodPut, f.path(""), body)
		if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), row.says) {
			t.Fatalf("%s: save = %d %s", row.what, got.Code, got.Body.String())
		}
	}
	// And the variables that do exist are the group's and the switch's.
	names := strings.Join(trafficVariableNames(), ",")
	for _, name := range []string{"group.name", "primarySite", "recoverySite", "message", "json.records"} {
		if !strings.Contains(names, name) {
			t.Fatalf("%s is not a variable a switch's template may use: %s", name, names)
		}
	}
	for _, name := range []string{"alert.name", "alert.severity"} {
		if strings.Contains(names, name) {
			t.Fatalf("%s is about an alert and a switch is not sent because of one: %s", name, names)
		}
	}
}

// What a switch may be: it moves traffic one way or the other, the names it
// moves are in the zone it updates, and it is always signed.
func TestASwitchIsRefusedWhenItCouldNotPossiblyWork(t *testing.T) {
	f := newTrafficFixture(t, nil, 0)
	for _, row := range []struct{ what, body, says string }{
		{"a switch that moves nothing", `{"note":"later"}`, "names neither"},
		{
			"a record outside the zone it updates",
			`{"dns":{"server":"192.0.2.53","zone":"example.com","tsigRef":"tsig-core",
			  "records":[{"name":"core.example.invalid","type":"A","value":"203.0.113.10","ttl":30}],"resolvers":["192.0.2.53"]}}`,
			"is not in the zone",
		},
		{
			"an unsigned update",
			`{"dns":{"server":"192.0.2.53","zone":"example.com",
			  "records":[{"name":"core.example.com","type":"A","value":"203.0.113.10","ttl":30}],"resolvers":["192.0.2.53"]}}`,
			"unsigned update",
		},
		{
			"no resolver to check at",
			`{"dns":{"server":"192.0.2.53","zone":"example.com","tsigRef":"tsig-core",
			  "records":[{"name":"core.example.com","type":"A","value":"203.0.113.10","ttl":30}],"resolvers":[]}}`,
			"proves nothing",
		},
		{
			"an A record holding an IPv6 address",
			`{"dns":{"server":"192.0.2.53","zone":"example.com","tsigRef":"tsig-core",
			  "records":[{"name":"core.example.com","type":"A","value":"2001:db8::1","ttl":30}],"resolvers":["192.0.2.53"]}}`,
			"cannot be an A record",
		},
		{
			"a webhook that is a GET",
			`{"webhook":{"method":"GET","url":"https://switch.example.invalid/","trustMode":"system"}}`,
			"POST or a PUT",
		},
		{
			"a webhook with the credential in the URL",
			`{"webhook":{"method":"POST","url":"https://user:pass@switch.example.invalid/","trustMode":"system"}}`,
			"credential directory",
		},
		{
			"a header whose value is written in the record",
			`{"webhook":{"method":"POST","url":"https://switch.example.invalid/","trustMode":"system",
			  "headers":[{"name":"Authorization","credentialRef":"","field":"token"}]}}`,
			"never from this record",
		},
		{
			"an https webhook with nothing to check its certificate against",
			`{"webhook":{"method":"POST","url":"https://switch.example.invalid/","trustMode":"ca"}}`,
			"caRef",
		},
	} {
		got := f.call(http.MethodPut, f.path(""), row.body)
		if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), row.says) {
			t.Fatalf("%s: save = %d %s", row.what, got.Code, got.Body.String())
		}
	}
}

// Who may do what. Reading a switch is reading the group; changing where a
// bank's traffic goes is the same authority as saying who may declare a
// disaster; and moving the traffic is its own grant again.
func TestWhoMayReadWriteAndCarryOutATrafficSwitch(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
	f.save(f.dnsSwitch())
	f.server.access.PutRole(access.Role{ID: "role-pg-read", Name: "Read", Permissions: []access.Permission{{Resource: "protection-groups", Action: "read"}}})
	f.server.access.PutRole(access.Role{ID: "role-pg-edit", Name: "Edit", Permissions: []access.Permission{
		{Resource: "protection-groups", Action: "read"}, {Resource: "protection-groups", Action: "update"},
	}})
	f.server.access.PutRole(access.Role{ID: "role-pg-authority", Name: "Authority", Permissions: []access.Permission{
		{Resource: "protection-groups", Action: "read"}, {Resource: "protection-groups", Action: trafficAuthorityAction},
	}})
	for subject, role := range map[string]string{"reader": "role-pg-read", "editor": "role-pg-edit", "authority": "role-pg-authority"} {
		f.server.access.PutBinding(access.Binding{ID: "b-" + subject, SubjectID: subject, RoleID: role, ScopeID: "scope-global"})
	}

	for _, row := range []struct {
		subject, method, path string
		want                  int
	}{
		{"reader", http.MethodGet, "", http.StatusOK},
		{"reader", http.MethodPut, "", http.StatusForbidden},
		{"reader", http.MethodPost, "/switch", http.StatusForbidden},
		// Being allowed to edit a group's recovery targets is not being allowed
		// to point its name at a host of your choosing.
		{"editor", http.MethodPut, "", http.StatusForbidden},
		{"authority", http.MethodPut, "", http.StatusOK},
		// And writing the switch down is not carrying it out.
		{"authority", http.MethodPost, "/switch", http.StatusForbidden},
		{"authority", http.MethodPost, "/observe", http.StatusForbidden},
	} {
		got := f.as(row.subject, row.method, f.path(row.path), f.dnsSwitch())
		if got.Code != row.want {
			t.Fatalf("%s %s %s = %d (want %d) %s", row.subject, row.method, row.path, got.Code, row.want, got.Body.String())
		}
	}
	if f.dns.updateCount() != 0 {
		t.Fatal("an update was sent by somebody who may not move traffic")
	}
}

// A switch is a standing instruction about one group. When the group goes, so
// does it: an instruction nothing can reach is one nobody will review.
func TestAGroupsTrafficSwitchGoesWhenTheGroupDoes(t *testing.T) {
	f := newTrafficFixture(t, nil, 0)
	f.save(f.webhookSwitch())
	if got := f.call(http.MethodDelete, "/api/v1/protection-groups/"+f.groupID, ""); got.Code != http.StatusNoContent {
		t.Fatalf("delete group = %d %s", got.Code, got.Body.String())
	}
	if _, ok := f.memory.TrafficSwitch(f.groupID); ok {
		t.Fatal("the deleted group's traffic switch is still stored")
	}
}

// Changing where a bank's traffic goes is audited field by field, with the
// credential references named and nothing they hold.
func TestWritingATrafficSwitchIsAuditedFieldByField(t *testing.T) {
	f := newTrafficFixture(t, nil, 0)
	f.save(f.webhookSwitch())
	events := f.memory.Audit()
	for _, event := range events {
		if event.Action != domain.AuditTrafficSwitch {
			continue
		}
		if event.Metadata["change"] != "created" || event.Metadata["groupId"] != f.groupID {
			t.Fatalf("event = %+v", event)
		}
		if !strings.Contains(event.Metadata["fields"], "switch-token") || !strings.Contains(event.Metadata["fields"], "webhook") {
			t.Fatalf("the audit record does not name what changed: %s", event.Metadata["fields"])
		}
		return
	}
	t.Fatalf("no traffic switch was audited; the log holds %d events", len(events))
}
