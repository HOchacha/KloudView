package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/auth"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

const (
	guesser = "198.51.100.7"
	thief   = "203.0.113.50"
)

// lock fails admin's sign-in from ip until the username is locked.
func (f *loginFixture) lock(t *testing.T, ip string) {
	t.Helper()
	for index := 0; index < loginFailuresPerUser; index++ {
		expectStatus(t, f.login(ip, "admin", "wrong"), http.StatusUnauthorized, "failure within the limit")
	}
	f.now = f.now.Add(time.Minute)
}

// lockedPasswordAlerts is what an operator's alert list shows of the
// locked-account alert, once until says it is there: the alert is raised off
// the response path.
func (f *loginFixture) lockedPasswordAlerts(t *testing.T, until func([]domain.Alert) bool) []domain.Alert {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		alerts := f.listLockedPasswordAlerts(t)
		if until(alerts) || time.Now().After(deadline) {
			return alerts
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *loginFixture) listLockedPasswordAlerts(t *testing.T) []domain.Alert {
	t.Helper()
	response := serve(f.handler, http.MethodGet, "/api/v1/alerts", "", func(r *http.Request) { r.Header.Set("X-KloudView-Subject", "admin") })
	expectStatus(t, response, http.StatusOK, "alert list")
	var list struct{ Items []domain.Alert }
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	var found []domain.Alert
	for _, alert := range list.Items {
		if strings.Contains(alert.Name, "locked account admin") {
			found = append(found, alert)
		}
	}
	return found
}

// matchedAudit is the audit log's record of correct passwords for a locked
// account.
func (f *loginFixture) matchedAudit() []domain.AuditEvent {
	var found []domain.AuditEvent
	for _, event := range f.memory.Audit() {
		if event.Metadata[domain.AuditLockedPasswordMatched] != "" {
			found = append(found, event)
		}
	}
	return found
}

func TestTheCorrectPasswordFromAForeignAddressWhileLockedRaisesAnAlert(t *testing.T) {
	received := make(chan string, 4)
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- string(body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer webhook.Close()
	f := newLoginFixture(t)
	f.memory.PutNotificationChannel(domain.NotificationChannel{ID: "channel-01", Name: "webhook", Type: "webhook", URL: webhook.URL, Enabled: true})
	f.memory.PutNotificationRoute(domain.NotificationRoute{ID: "route-01", Name: "all firing", ChannelIDs: []string{"channel-01"}, Events: []string{"firing"}, Enabled: true})
	f.lock(t, guesser)

	refused := f.login(thief, "admin", adminPassword)
	expectStatus(t, refused, http.StatusTooManyRequests, "correct password while locked")
	if cookie := refused.Header().Get("Set-Cookie"); cookie != "" {
		t.Fatalf("a locked sign-in set a cookie: %s", cookie)
	}

	alerts := f.lockedPasswordAlerts(t, func(alerts []domain.Alert) bool { return len(alerts) > 0 })
	if len(alerts) != 1 || alerts[0].Severity != "critical" || alerts[0].Status != "firing" ||
		!strings.Contains(alerts[0].Summary, thief) || !strings.Contains(alerts[0].Summary, guesser) {
		t.Fatalf("alerts = %+v, want one critical firing alert naming %s and %s", alerts, thief, guesser)
	}
	select {
	case body := <-received:
		if !strings.Contains(body, "locked account admin") {
			t.Fatalf("delivered %s, want the locked-account alert", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the alert was not delivered to the notification route")
	}

	matched := f.matchedAudit()
	if len(matched) != 1 || matched[0].Actor != "admin" || !matched[0].ByPerson() || matched[0].RefusedSignIn() ||
		matched[0].Metadata["status"] != "429" || !strings.HasPrefix(matched[0].SourceIP, thief+":") {
		t.Fatalf("audit = %+v, want one 429 by admin from %s, filed with people's events and not with refusals", matched, thief)
	}
	for _, event := range f.memory.Audit() {
		raw, _ := json.Marshal(event)
		if strings.Contains(string(raw), adminPassword) || strings.Contains(string(raw), "$2a$") {
			t.Fatalf("the audit log holds the password or its hash: %s", raw)
		}
	}
	if strings.Contains(alerts[0].Summary, adminPassword) || strings.Contains(alerts[0].Summary, "$2a$") {
		t.Fatalf("the alert holds the password or its hash: %s", alerts[0].Summary)
	}

	// A second match updates the open alert rather than raising another.
	expectStatus(t, f.login("203.0.113.51", "admin", adminPassword), http.StatusTooManyRequests, "second match")
	first := alerts[0]
	updated := f.lockedPasswordAlerts(t, func(alerts []domain.Alert) bool {
		return len(alerts) > 1 || len(alerts) == 1 && alerts[0].UpdatedAt.After(first.UpdatedAt)
	})
	if len(updated) != 1 || updated[0].ID != first.ID || len(f.matchedAudit()) != 2 {
		t.Fatalf("after a second match: alerts %+v and %d audit events, want the first alert updated and 2 events", updated, len(f.matchedAudit()))
	}

	// The match neither unlocked the account nor refunded a failure: the
	// guesser's own address is still refused until the window passes.
	expectStatus(t, f.login(guesser, "admin", adminPassword), http.StatusTooManyRequests, "owner after the match")
	f.now = f.now.Add(loginWindow - time.Minute)
	expectStatus(t, f.login(guesser, "admin", adminPassword), http.StatusOK, "after the window")
}

func TestNoAlertForTheOwnersAddressesOrAWrongPassword(t *testing.T) {
	const home = "192.0.2.44"
	f := newLoginFixture(t)
	expectStatus(t, f.login(home, "admin", adminPassword), http.StatusOK, "the owner signs in from home")
	f.lock(t, guesser)

	// The address that caused the lock, as when the owner mistyped.
	expectStatus(t, f.login(guesser, "admin", adminPassword), http.StatusTooManyRequests, "from the locking address")
	// An address the owner signed in from before.
	expectStatus(t, f.login(home, "admin", adminPassword), http.StatusTooManyRequests, "from home")
	// A foreign address with a wrong password.
	expectStatus(t, f.login(thief, "admin", "still-wrong"), http.StatusTooManyRequests, "wrong password from afar")

	if matched := f.matchedAudit(); len(matched) != 0 {
		t.Fatalf("audit = %+v, want no match", matched)
	}
	// Neither spent a check: the next foreign correct password is caught, and
	// it is the only alert.
	expectStatus(t, f.login("203.0.113.60", "admin", adminPassword), http.StatusTooManyRequests, "correct password from afar")
	alerts := f.lockedPasswordAlerts(t, func(alerts []domain.Alert) bool { return len(alerts) > 0 })
	if len(alerts) != 1 || !strings.Contains(alerts[0].Summary, "203.0.113.60") || len(f.matchedAudit()) != 1 {
		t.Fatalf("alerts = %+v, want the foreign match alone", alerts)
	}
}

// The response to a locked account carries nothing of whether the password was
// right: status, headers and body are the same bytes.
func TestTheLockedAnswerIsTheSameForARightAndAWrongPassword(t *testing.T) {
	f := newLoginFixture(t)
	f.lock(t, guesser)
	for _, from := range [][2]string{{guesser, guesser}, {thief, "203.0.113.51"}} {
		wrong := f.login(from[0], "admin", "wrong")
		right := f.login(from[1], "admin", adminPassword)
		if wrong.Code != right.Code || wrong.Body.String() != right.Body.String() || fmt.Sprint(wrong.Header()) != fmt.Sprint(right.Header()) {
			t.Fatalf("from %v: wrong password gave %d %v %q, right gave %d %v %q", from,
				wrong.Code, wrong.Header(), wrong.Body.String(), right.Code, right.Header(), right.Body.String())
		}
		expectStatus(t, right, http.StatusTooManyRequests, "locked")
	}
}

// A locked username has at most loginLockedChecks passwords checked per window,
// right or wrong, so the check costs a fraction of the failures that locked it.
func TestALockedUsernameHasItsPasswordCheckedAFewTimesPerWindow(t *testing.T) {
	f := newLoginFixture(t)
	f.lock(t, guesser)
	for index := 0; index < loginLockedChecks; index++ {
		f.login(fmt.Sprintf("203.0.113.%d", 100+index), "admin", "wrong")
	}
	expectStatus(t, f.login(thief, "admin", adminPassword), http.StatusTooManyRequests, "past the checks")
	if matched := f.matchedAudit(); len(matched) != 0 {
		t.Fatalf("audit = %+v, want no match once the window's checks are spent", matched)
	}

	// The checks come back with the next window's lock.
	f.now = f.now.Add(loginWindow)
	f.lock(t, guesser)
	expectStatus(t, f.login(thief, "admin", adminPassword), http.StatusTooManyRequests, "next window")
	alerts := f.lockedPasswordAlerts(t, func(alerts []domain.Alert) bool { return len(alerts) > 0 })
	if len(alerts) != 1 || len(f.matchedAudit()) != 1 {
		t.Fatalf("alerts = %+v, want one in the next window", alerts)
	}
}

// Sign-in checks one password hash for an unknown name, a disabled account and
// an active one alike, on the normal path and on the locked one, so its timing
// does not say which it was. A locked name has its checks bounded per window
// whether or not it has an account, and a disabled account's correct password
// is no match.
func TestSignInChecksOneHashWhetherOrNotTheAccountExists(t *testing.T) {
	const retiredPassword = "retired-password"
	f := newLoginFixture(t)
	hash, err := auth.HashPassword(retiredPassword)
	if err != nil {
		t.Fatal(err)
	}
	f.memory.PutUser(domain.User{ID: "user-retired", Username: "retired", PasswordHash: hash, Status: "disabled", CreatedAt: time.Now().UTC()})
	var checks atomic.Int64
	f.server.checkPassword = func(hash, password string) bool {
		checks.Add(1)
		return auth.CheckPassword(hash, password)
	}
	accounts := []struct{ username, password string }{{"admin", "wrong"}, {"retired", retiredPassword}, {"nobody", "anything"}}
	checked := func(ip, username, password string, want int64, what string) {
		t.Helper()
		before := checks.Load()
		f.login(ip, username, password)
		if got := checks.Load() - before; got != want {
			t.Fatalf("%s for %s: %d hash checks, want %d", what, username, got, want)
		}
	}

	for index, account := range accounts {
		checked(fmt.Sprintf("192.0.2.%d", 10+index), account.username, account.password, 1, "normal sign-in")
	}
	for index, account := range accounts {
		locker := fmt.Sprintf("198.51.100.%d", 10+index)
		for range loginFailuresPerUser {
			f.login(locker, account.username, "wrong")
		}
		for check := range loginLockedChecks {
			checked(fmt.Sprintf("203.0.113.%d", 10*index+check), account.username, account.password, 1, "locked, foreign address")
		}
		checked(fmt.Sprintf("203.0.113.%d", 10*index+9), account.username, account.password, 0, "locked, checks spent")
		checked(locker, account.username, account.password, 0, "locked, the locking address")
	}
	if matched := f.matchedAudit(); len(matched) != 0 {
		t.Fatalf("audit = %+v, want no match: neither a decoy nor a disabled account matches", matched)
	}
}
