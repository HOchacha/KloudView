package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// The rule the rest of this product already keeps, applied to moving traffic:
// an outcome nobody knows is recorded as unknown and handed to a person, and
// never retried on its own. See runbook_unknown_test.go for the same rule on a
// procedure's steps.
//
// Each test here is a way of not knowing, and each one has a wrong answer that
// is worse than no answer: "nothing happened" about a request the far end may
// have carried out invites somebody to send it again, and a bank's traffic
// moves twice.

// observeNow looks from outside and returns the attempt that look settled.
func (f *trafficFixture) observeNow() domain.TrafficSwitchAttempt {
	f.t.Helper()
	got := f.call(http.MethodPost, f.path("/observe"), "")
	if got.Code != http.StatusOK {
		f.t.Fatalf("observe = %d %s", got.Code, got.Body.String())
	}
	var attempt domain.TrafficSwitchAttempt
	if err := json.Unmarshal(got.Body.Bytes(), &attempt); err != nil {
		f.t.Fatal(err)
	}
	return attempt
}

// hookSwitchWithTimeout is a webhook switch with no credential in it, given a
// timeout of its own.
func (f *trafficFixture) hookSwitchWithTimeout(seconds int) string {
	return fmt.Sprintf(`{"webhook":{"method":"POST","url":%q,"trustMode":"system","timeoutSeconds":%d}}`, f.hookURL, seconds)
}

// A webhook that was sent and never answered is not "nothing happened". The far
// end holds the request and may have moved the traffic with it, so the outcome
// is unknown, the words say the request may have arrived, and the attempt stays
// open so nobody sends a second one.
func TestAWebhookWhoseAnswerWasLostIsUnknownAndSaysItMayHaveArrived(t *testing.T) {
	for _, row := range []struct {
		what    string
		arrange func(*trafficFixture)
	}{
		{"it never answered in time", func(f *trafficFixture) { f.hook.delay = 3 * time.Second }},
		{"it took the request and closed the connection", func(f *trafficFixture) { f.hook.silent = true }},
	} {
		t.Run(row.what, func(t *testing.T) {
			f := newTrafficFixture(t, nil, 0)
			row.arrange(f)
			f.save(f.hookSwitchWithTimeout(1))

			attempt := f.switchNow()
			if requests, _, _ := f.hook.seen(); requests != 1 {
				t.Fatalf("the far end saw %d requests, want the one this test is about", requests)
			}
			if attempt.Webhook == nil || !attempt.Webhook.AnswerLost || attempt.Webhook.Accepted {
				t.Fatalf("webhook = %+v, want an answer recorded as lost", attempt.Webhook)
			}
			if attempt.Outcome != domain.TrafficUnknown {
				t.Fatalf("outcome = %s, want %s: the far end may have carried the request out\nsummary: %s",
					attempt.Outcome, domain.TrafficUnknown, attempt.Summary)
			}
			if !strings.Contains(attempt.Summary, "may have received") {
				t.Fatalf("summary = %q, want it to say the request may have been received", attempt.Summary)
			}
			if !attempt.Open() {
				t.Fatalf("the attempt closed on a lost answer: %+v", attempt)
			}
			// And the one thing that must not happen: a second request.
			if got := f.call(http.MethodPost, f.path("/switch"), ""); got.Code != http.StatusConflict {
				t.Fatalf("a second switch over a lost answer = %d %s", got.Code, got.Body.String())
			}
			if requests, _, _ := f.hook.seen(); requests != 1 {
				t.Fatalf("the far end saw %d requests: the switch was sent twice", requests)
			}
		})
	}
}

// A webhook the far end answered, however it answered, is a webhook whose
// outcome is known: it received the request and said what it said. Only a lost
// answer is unknown, so a refusal still reads as a refusal.
func TestAWebhookThatWasAnsweredIsNotRecordedAsALostAnswer(t *testing.T) {
	f := newTrafficFixture(t, nil, 0)
	f.hook.status = http.StatusInternalServerError
	f.save(f.hookSwitchWithTimeout(5))

	attempt := f.switchNow()
	if attempt.Webhook.AnswerLost {
		t.Fatalf("a 500 was recorded as a lost answer: %+v", attempt.Webhook)
	}
	if attempt.Outcome != domain.TrafficDidNotTakeEffect || attempt.Open() {
		t.Fatalf("attempt = %s open=%v, want a closed did-not-take-effect", attempt.Outcome, attempt.Open())
	}
}

// A lost webhook answer does not become known when the DNS half is settled. A
// switch whose names are proven not to have moved still leaves a request the
// far end may be holding, so the whole reads unknown and not as proof that
// nothing happened.
func TestALostWebhookAnswerSurvivesTheDNSHalfBeingSettled(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
	// A DNS server that accepts the update and changes nothing, and a far end
	// that takes the request and never answers.
	f.dns.apply = false
	f.hook.silent = true
	f.save(fmt.Sprintf(`{"webhook":{"method":"POST","url":%q,"trustMode":"pin","pin":%q,"timeoutSeconds":1},
		"dns":{"server":%q,"zone":"example.com","tsigRef":"tsig-core",
		"records":[{"name":"core.example.com","type":"A","value":"203.0.113.10","ttl":30}],
		"resolvers":[%q],"timeoutSeconds":2}}`, f.hookTLS.URL+"/switch", f.hookTLS.Pin, f.dns.Addr, f.dns.Addr))

	sent := f.switchNow()
	if !sent.Webhook.AnswerLost || !sent.Open() {
		t.Fatalf("attempt = %+v, want an open attempt with a lost webhook answer", sent)
	}
	settled := f.observeNow()
	if settled.DNS.Outcome() != domain.TrafficDidNotTakeEffect {
		t.Fatalf("the DNS half = %s, want did-not-take-effect: the name still answers with the old address", settled.DNS.Outcome())
	}
	if settled.Outcome != domain.TrafficUnknown {
		t.Fatalf("outcome = %s, want unknown: the far end may be holding a request nobody can account for\nsummary: %s",
			settled.Outcome, settled.Summary)
	}
}

// A DNS update whose answer was lost leaves its attempt open. The server may
// have applied it, so a second switch is refused and the question is settled by
// looking from outside.
func TestADNSUpdateWhoseAnswerWasLostLeavesTheAttemptOpenAndBlocksASecondSwitch(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
	f.save(f.dnsSwitch())
	// A server that reads the update, applies it, and never answers: the state a
	// cut cable or a server that dies mid-exchange leaves.
	f.dns.mu.Lock()
	f.dns.silent = true
	f.dns.mu.Unlock()

	attempt := f.switchNow()
	if f.dns.updateCount() != 1 {
		t.Fatalf("the fake saw %d updates, want the one this test is about", f.dns.updateCount())
	}
	if attempt.DNS == nil || !attempt.DNS.AnswerLost {
		t.Fatalf("dns = %+v, want the answer recorded as lost", attempt.DNS)
	}
	if attempt.Outcome != domain.TrafficUnknown || !attempt.Open() {
		t.Fatalf("attempt = %s open=%v, want an open unknown\nsummary: %s", attempt.Outcome, attempt.Open(), attempt.Summary)
	}
	if !strings.Contains(attempt.Summary, "may have applied") {
		t.Fatalf("summary = %q, want it to say the server may have applied the update", attempt.Summary)
	}
	if open, ok := f.memory.OpenTrafficSwitchAttempt(f.groupID); !ok || open.ID != attempt.ID {
		t.Fatalf("the open attempt is %+v %v", open, ok)
	}

	// A second switch is refused while nobody knows.
	refusal := f.call(http.MethodPost, f.path("/switch"), "")
	if refusal.Code != http.StatusConflict || !strings.Contains(refusal.Body.String(), "traffic_switch_in_flight") {
		t.Fatalf("a second switch = %d %s", refusal.Code, refusal.Body.String())
	}
	if f.dns.updateCount() != 1 {
		t.Fatalf("a second update was sent: the fake has seen %d", f.dns.updateCount())
	}

	// And looking from outside settles it, with nothing sent.
	f.dns.mu.Lock()
	f.dns.silent = false
	f.dns.mu.Unlock()
	settled := f.observeNow()
	if settled.ID != attempt.ID || settled.Open() || !settled.SettledFromOutside {
		t.Fatalf("the look settled %+v", settled)
	}
	if settled.Outcome != domain.TrafficTookEffect {
		t.Fatalf("outcome = %s, want took-effect: the name answers with the new address\nsummary: %s", settled.Outcome, settled.Summary)
	}
	if f.dns.updateCount() != 1 {
		t.Fatalf("settling sent the update again: the fake has seen %d", f.dns.updateCount())
	}
}

// A DNS server that was never reached is a different thing: nothing was sent,
// so the attempt closes rather than standing open for somebody to settle.
func TestAnUpdateToAServerThatRefusedTheConnectionDoesNotHoldTheAttemptOpen(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
	f.save(f.dnsSwitch())
	f.dns.stop()

	attempt := f.switchNow()
	if attempt.DNS.AnswerLost {
		t.Fatalf("a refused connection was recorded as a lost answer: %+v", attempt.DNS)
	}
	if attempt.Open() {
		t.Fatalf("the attempt stands open although nothing was sent: %+v", attempt)
	}
}

// Deleting a switch while an attempt is open would throw away the one record
// saying an update may be in flight, and with it the only reason a second
// switch is refused. The deletion is refused and says what to do first.
func TestASwitchIsNotDeletedWhileAnAttemptIsStillOpen(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 0)
	f.save(f.dnsSwitch())
	f.dns.mu.Lock()
	f.dns.silent = true
	f.dns.mu.Unlock()
	open := f.switchNow()
	if !open.Open() {
		t.Fatalf("this test needs an open attempt: %+v", open)
	}

	got := f.call(http.MethodDelete, f.path(""), "")
	if got.Code != http.StatusConflict {
		t.Fatalf("delete over an open attempt = %d %s", got.Code, got.Body.String())
	}
	if !strings.Contains(got.Body.String(), open.ID) || !strings.Contains(got.Body.String(), "looking from outside") {
		t.Fatalf("the refusal does not say what to settle or how: %s", got.Body.String())
	}
	if _, ok := f.memory.TrafficSwitch(f.groupID); !ok {
		t.Fatal("the switch was removed by a refused delete")
	}
	if _, ok := f.memory.OpenTrafficSwitchAttempt(f.groupID); !ok {
		t.Fatal("the open attempt was removed by a refused delete")
	}

	// Settled from outside, the switch can be taken away.
	f.dns.mu.Lock()
	f.dns.silent = false
	f.dns.mu.Unlock()
	f.observeNow()
	if got := f.call(http.MethodDelete, f.path(""), ""); got.Code != http.StatusNoContent {
		t.Fatalf("delete after settling = %d %s", got.Code, got.Body.String())
	}
}

// A look taken while clients may still be holding the old address cannot tell a
// switch that did not work from one that worked a moment ago. It says so, and
// says how long is left, instead of reporting a failure.
func TestALookInsideTheOldTTLSaysSoRatherThanReportingAFailure(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 600)
	// A resolver still answering from what it cached before the update.
	f.dns.apply = false
	f.save(f.dnsSwitch())

	sent := f.switchNow()
	if sent.Outcome != domain.TrafficUnknown {
		t.Fatalf("the switch itself = %s, want unknown inside the old TTL\nsummary: %s", sent.Outcome, sent.Summary)
	}

	look := f.observeNow()
	if look.Outcome != domain.TrafficUnknown {
		t.Fatalf("the look = %s, want unknown: a resolver inside the old TTL proves nothing\nsummary: %s", look.Outcome, look.Summary)
	}
	if !strings.Contains(look.Summary, "look again") {
		t.Fatalf("summary = %q, want it to say to look again once the window has passed", look.Summary)
	}
	record := look.DNS.Records[0]
	if !record.OldTTLKnown || record.OldTTLSeconds != 600 {
		t.Fatalf("the look forgot how long clients may keep the old address: %+v", record)
	}
	if !strings.Contains(record.OldTTLSummary, "up to 10 minutes") {
		t.Fatalf("oldTtlSummary = %q", record.OldTTLSummary)
	}
	// And once the window has passed, the same answer is proof. The attempt
	// recorded the window, so moving the clock is enough.
	past := f.memory.TrafficSwitchAttempts(f.groupID)
	for _, attempt := range past {
		if attempt.SentAt == nil {
			continue
		}
		long := attempt.SentAt.Add(-2 * time.Hour)
		attempt.SentAt, attempt.StartedAt = &long, long
		f.memory.PutTrafficSwitchAttempt(attempt)
	}
	if after := f.observeNow(); after.Outcome != domain.TrafficDidNotTakeEffect {
		t.Fatalf("after the old TTL ran out the look = %s, want did-not-take-effect\nsummary: %s", after.Outcome, after.Summary)
	}
}

// A look with no switch behind it reports what the names answer and claims no
// window it never read.
func TestALookWithNoSwitchBehindItClaimsNoOldTTL(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 600)
	f.save(f.dnsSwitch())
	look := f.observeNow()
	if look.DNS.Records[0].OldTTLKnown {
		t.Fatalf("a look with nothing behind it claims an old TTL: %+v", look.DNS.Records[0])
	}
}

// A server that stops between opening the attempt and hearing the answer comes
// back holding what each name answered before the update. Without it the next
// look would read a resolver inside the old TTL as proof the switch failed.
func TestARestartInTheMiddleOfASwitchKeepsWhatTheNamesAnsweredBefore(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 600)
	f.dns.apply = false
	f.save(f.dnsSwitch())

	// The state as it stood at the instant the update was on the wire.
	var state []byte
	f.dns.onUpdate = func() {
		var err error
		if state, err = f.memory.MarshalState(false); err != nil {
			f.t.Error(err)
		}
	}
	f.switchNow()

	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, state, 0o600); err != nil {
		t.Fatal(err)
	}
	restored, err := store.NewPersistent(path)
	if err != nil {
		t.Fatal(err)
	}
	open, ok := restored.OpenTrafficSwitchAttempt(f.groupID)
	if !ok {
		t.Fatal("the restarted server does not see the attempt that was in flight")
	}
	if len(open.DNS.Records) != 1 || !open.DNS.Records[0].OldTTLKnown || open.DNS.Records[0].OldTTLSeconds != 600 {
		t.Fatalf("the open attempt does not carry what the name answered before the update: %+v", open.DNS)
	}
	if open.SentAt == nil {
		t.Fatalf("the open attempt does not say when the update left: %+v", open)
	}

	restarted := New(restored, "test-token", "")
	restarted.outbound, restarted.credentials = loopbackGuard(), f.server.credentials
	look := httptest.NewRequest(http.MethodPost, f.path("/observe"), strings.NewReader(""))
	look.Header.Set("X-KloudView-Subject", "admin")
	settled := httptest.NewRecorder()
	restarted.Handler().ServeHTTP(settled, look)
	if settled.Code != http.StatusOK {
		t.Fatalf("observe after the restart = %d %s", settled.Code, settled.Body.String())
	}
	var attempt domain.TrafficSwitchAttempt
	if err := json.Unmarshal(settled.Body.Bytes(), &attempt); err != nil {
		t.Fatal(err)
	}
	if attempt.Outcome != domain.TrafficUnknown {
		t.Fatalf("outcome = %s, want unknown: the look was taken inside the old TTL\nsummary: %s", attempt.Outcome, attempt.Summary)
	}
}

// A token in a request over plain http is a token handed to everybody on the
// path. It is refused when the switch is saved, in words that say which header
// and which file.
func TestAWebhookCredentialIsRefusedOverPlainHTTP(t *testing.T) {
	f := newTrafficFixture(t, nil, 0)
	body := fmt.Sprintf(`{"webhook":{"method":"POST","url":"http://lb-api.example.com/failover",
		"headers":[{"name":"Authorization","credentialRef":"switch-token","field":"token"}]}}`)
	got := f.call(http.MethodPut, f.path(""), body)
	if got.Code != http.StatusBadRequest {
		t.Fatalf("save = %d %s", got.Code, got.Body.String())
	}
	for _, want := range []string{"invalid_webhook", "Authorization", "switch-token", "https"} {
		if !strings.Contains(got.Body.String(), want) {
			t.Fatalf("the refusal does not name %s: %s", want, got.Body.String())
		}
	}
	// A plain http webhook that carries no credential is still allowed: a load
	// balancer's API on a management network often speaks it, and there is
	// nothing on the wire for anybody to take.
	plain := fmt.Sprintf(`{"webhook":{"method":"POST","url":"http://lb-api.example.com/failover"}}`)
	if got := f.call(http.MethodPut, f.path(""), plain); got.Code != http.StatusCreated && got.Code != http.StatusOK {
		t.Fatalf("a plain http webhook with no credential = %d %s", got.Code, got.Body.String())
	}
	// And one saved before this rule existed is refused when it would be sent,
	// before the credential is read, so the token never reaches the wire.
	stored, _ := f.memory.TrafficSwitch(f.groupID)
	stored.Webhook.Headers = []domain.TrafficHeader{{Name: "Authorization", CredentialRef: "switch-token", Field: "token"}}
	f.memory.PutTrafficSwitch(stored)
	send := f.call(http.MethodPost, f.path("/switch"), "")
	if send.Code != http.StatusBadRequest || !strings.Contains(send.Body.String(), "plain http") {
		t.Fatalf("switch = %d %s", send.Code, send.Body.String())
	}
}

// Nothing any of the ways of not knowing produces carries a secret either.
func TestNoWayOfNotKnowingCarriesASecret(t *testing.T) {
	f := newTrafficFixture(t, map[string]string{"core.example.com.|A": "192.0.2.5"}, 60)
	rendered := []string{}
	collect := func(label string, got *httptest.ResponseRecorder) {
		rendered = append(rendered, label+": "+got.Body.String())
	}
	// A webhook with a credential in it, over https, whose answer is lost.
	f.hook.delay = 2 * time.Second
	collect("save", f.call(http.MethodPut, f.path(""), fmt.Sprintf(
		`{"webhook":{"method":"POST","url":%q,"trustMode":"pin","pin":%q,"timeoutSeconds":1,
		  "headers":[{"name":"Authorization","credentialRef":"switch-token","field":"token"}]},
		  "dns":{"server":%q,"zone":"example.com","tsigRef":"tsig-core",
		  "records":[{"name":"core.example.com","type":"A","value":"203.0.113.10","ttl":30}],
		  "resolvers":[%q],"timeoutSeconds":2}}`, f.hookTLS.URL+"/switch", f.hookTLS.Pin, f.dns.Addr, f.dns.Addr)))
	collect("lost webhook answer", f.call(http.MethodPost, f.path("/switch"), ""))
	collect("read with an open attempt", f.call(http.MethodGet, f.path(""), ""))
	collect("delete refused", f.call(http.MethodDelete, f.path(""), ""))
	collect("second switch refused", f.call(http.MethodPost, f.path("/switch"), ""))
	collect("settled from outside", f.call(http.MethodPost, f.path("/observe"), ""))
	collect("credential over plain http", f.call(http.MethodPut, f.path(""), fmt.Sprintf(
		`{"webhook":{"method":"POST","url":"http://lb.example.com/x",
		  "headers":[{"name":"Authorization","credentialRef":"switch-token","field":"token"}]}}`)))
	collect("audit", f.call(http.MethodGet, "/api/v1/audit-events?limit=200", ""))
	state, err := f.memory.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	rendered = append(rendered, "state: "+string(state))

	for _, secret := range []string{testTSIGSecret, testWebhookTokn, "wh0-m0ved-the-traffic"} {
		for _, output := range rendered {
			if strings.Contains(output, secret) {
				label, _, _ := strings.Cut(output, ":")
				t.Fatalf("%s carries a secret (%s)", label, secret)
			}
		}
	}
	if !strings.Contains(strings.Join(rendered, "\n"), "switch-token") {
		t.Fatal("nothing in the output names the credential, so the grep proved nothing")
	}
}
