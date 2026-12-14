package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/auth"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

const adminPassword = "right-password"

type loginFixture struct {
	server  *Server
	handler http.Handler
	memory  *store.Memory
	now     time.Time
	port    int
}

func newLoginFixture(t *testing.T) *loginFixture {
	t.Helper()
	memory := store.NewMemory()
	hash, err := auth.HashPassword(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	memory.PutUser(domain.User{ID: "user-admin", Username: "admin", PasswordHash: hash, Status: "active", CreatedAt: time.Now().UTC()})
	server := New(memory, "token", "")
	fixture := &loginFixture{server: server, handler: server.Handler(), memory: memory, now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	server.logins.now = func() time.Time { return fixture.now }
	return fixture
}

// login signs in from ip, on a new source port each time as a client would.
func (f *loginFixture) login(ip, username, password string, headers ...string) *httptest.ResponseRecorder {
	f.port++
	body := fmt.Sprintf(`{"username":%q,"password":%q}`, username, password)
	return serve(f.handler, http.MethodPost, "/api/v1/auth/login", body, func(r *http.Request) {
		r.RemoteAddr = ip + ":" + strconv.Itoa(40000+f.port)
		for index := 0; index+1 < len(headers); index += 2 {
			r.Header.Set(headers[index], headers[index+1])
		}
	})
}

func expectStatus(t *testing.T, response *httptest.ResponseRecorder, want int, what string) {
	t.Helper()
	if response.Code != want {
		t.Fatalf("%s: status = %d, want %d, body = %s", what, response.Code, want, response.Body.String())
	}
}

// retryAfter is the Retry-After header of a 429, in seconds.
func retryAfter(t *testing.T, response *httptest.ResponseRecorder) int {
	t.Helper()
	seconds, err := strconv.Atoi(response.Header().Get("Retry-After"))
	if err != nil || seconds <= 0 {
		t.Fatalf("Retry-After = %q, want a positive number of seconds", response.Header().Get("Retry-After"))
	}
	return seconds
}

func TestTheTwentyFirstFailureFromOneAddressIsRefused(t *testing.T) {
	f := newLoginFixture(t)
	for index := 0; index < loginFailuresPerIP; index++ {
		expectStatus(t, f.login("198.51.100.7", fmt.Sprintf("guess-%d", index), "wrong"), http.StatusUnauthorized, "failure within the limit")
	}
	// The right password is refused too: the limit applies before it is checked.
	refused := f.login("198.51.100.7", "admin", adminPassword)
	expectStatus(t, refused, http.StatusTooManyRequests, "21st attempt from the address")
	if seconds := retryAfter(t, refused); seconds != int(loginWindow.Seconds()) {
		t.Fatalf("Retry-After = %d, want the full window %d", seconds, int(loginWindow.Seconds()))
	}
	expectStatus(t, f.login("198.51.100.8", "admin", adminPassword), http.StatusOK, "another address")
}

func TestTheEleventhFailureForOneUsernameIsRefusedFromAnyAddress(t *testing.T) {
	f := newLoginFixture(t)
	for index := 0; index < loginFailuresPerUser; index++ {
		// Case and spacing do not make a new username.
		name := []string{"admin", "Admin", " ADMIN "}[index%3]
		expectStatus(t, f.login(fmt.Sprintf("203.0.113.%d", index+1), name, "wrong"), http.StatusUnauthorized, "failure within the limit")
	}
	refused := f.login("203.0.113.200", "admin", adminPassword)
	expectStatus(t, refused, http.StatusTooManyRequests, "11th attempt at the username")
	retryAfter(t, refused)
	expectStatus(t, f.login("203.0.113.200", "operator", "wrong"), http.StatusUnauthorized, "another username")
}

func TestSigningInClearsTheUsernamesFailures(t *testing.T) {
	f := newLoginFixture(t)
	for index := 0; index < loginFailuresPerUser-1; index++ {
		expectStatus(t, f.login("192.0.2.10", "admin", "typo"), http.StatusUnauthorized, "typo")
	}
	expectStatus(t, f.login("192.0.2.10", "admin", adminPassword), http.StatusOK, "sign-in")
	for index := 0; index < loginFailuresPerUser-1; index++ {
		expectStatus(t, f.login("192.0.2.11", "admin", "typo"), http.StatusUnauthorized, "typo after signing in")
	}
	expectStatus(t, f.login("192.0.2.11", "admin", adminPassword), http.StatusOK, "sign-in after 18 failures, 9 since the last success")
}

func TestForwardingHeadersDoNotChangeTheAddressCounted(t *testing.T) {
	f := newLoginFixture(t)
	for index := 0; index < loginFailuresPerIP; index++ {
		forged := fmt.Sprintf("10.9.8.%d", index)
		expectStatus(t, f.login("198.51.100.7", fmt.Sprintf("guess-%d", index), "wrong", "X-Forwarded-For", forged, "X-Real-IP", forged), http.StatusUnauthorized, "failure within the limit")
	}
	expectStatus(t, f.login("198.51.100.7", "admin", adminPassword, "X-Forwarded-For", "10.9.9.9"), http.StatusTooManyRequests, "a new forwarded address")
}

func TestAnIPv6ClientIsCountedByItsSlash64(t *testing.T) {
	f := newLoginFixture(t)
	for index := 0; index < loginFailuresPerIP; index++ {
		expectStatus(t, f.login(fmt.Sprintf("[2001:db8:1:2::%x]", index+1), fmt.Sprintf("guess-%d", index), "wrong"), http.StatusUnauthorized, "failure within the limit")
	}
	expectStatus(t, f.login("[2001:db8:1:2:ffff::1]", "admin", adminPassword), http.StatusTooManyRequests, "same /64")
	expectStatus(t, f.login("[2001:db8:1:3::1]", "admin", adminPassword), http.StatusOK, "next /64")
}

func TestFailuresAgeOutOfTheWindow(t *testing.T) {
	f := newLoginFixture(t)
	for index := 0; index < loginFailuresPerUser; index++ {
		expectStatus(t, f.login("192.0.2.10", "admin", "wrong"), http.StatusUnauthorized, "failure within the limit")
	}
	f.now = f.now.Add(4 * time.Minute)
	refused := f.login("192.0.2.10", "admin", adminPassword)
	expectStatus(t, refused, http.StatusTooManyRequests, "4 minutes later")
	if seconds := retryAfter(t, refused); seconds != 6*60 {
		t.Fatalf("Retry-After = %d, want 360", seconds)
	}
	f.now = f.now.Add(6 * time.Minute)
	expectStatus(t, f.login("192.0.2.10", "admin", adminPassword), http.StatusOK, "10 minutes after the failures")
}

// Concurrent guesses are counted as they start, so a burst cannot all pass the
// check before the first of them fails.
func TestConcurrentGuessesShareTheLimit(t *testing.T) {
	f := newLoginFixture(t)
	codes := make(chan int, 40)
	var wg sync.WaitGroup
	for index := 0; index < cap(codes); index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			body := `{"username":"admin","password":"wrong"}`
			codes <- serve(f.handler, http.MethodPost, "/api/v1/auth/login", body, func(r *http.Request) {
				r.RemoteAddr = fmt.Sprintf("203.0.113.%d:5000", index+1)
			}).Code
		}(index)
	}
	wg.Wait()
	close(codes)
	counts := map[int]int{}
	for code := range codes {
		counts[code]++
	}
	if counts[http.StatusUnauthorized] != loginFailuresPerUser || counts[http.StatusTooManyRequests] != cap(codes)-loginFailuresPerUser {
		t.Fatalf("statuses = %v, want %d checked and the rest refused", counts, loginFailuresPerUser)
	}
}

// The tables stay at their cap, and freeing a locked key takes loginMaxKeys
// fresher keys: one address runs into its own limit long before.
func TestTheKeyCapHoldsWithoutFreeingALockedUsername(t *testing.T) {
	f := newLoginFixture(t)
	// The 10,000 unknown names below would each pay a decoy bcrypt check, some
	// 12 minutes in all; the tables are what this test is about.
	f.server.checkPassword = func(hash, password string) bool {
		return hash != auth.DecoyHash && auth.CheckPassword(hash, password)
	}
	for index := 0; index < loginFailuresPerUser; index++ {
		f.login("192.0.2.1", "admin", "wrong")
	}
	f.now = f.now.Add(time.Minute)
	expectStatus(t, f.login("192.0.2.1", "admin", adminPassword), http.StatusTooManyRequests, "admin locked")
	for index := 0; index < loginFailuresPerIP; index++ {
		f.login("192.0.2.1", fmt.Sprintf("filler-%d", index), "wrong")
	}
	expectStatus(t, f.login("192.0.2.1", "filler-x", "wrong"), http.StatusTooManyRequests, "one address making new usernames")

	// A spread of addresses fills both tables to the cap.
	for index := 0; index < loginMaxKeys && len(f.server.logins.users.keys) < loginMaxKeys; index++ {
		f.login(fmt.Sprintf("10.%d.%d.%d", index>>16&255, index>>8&255, index&255), fmt.Sprintf("spread-%d", index), "wrong")
	}
	if users := len(f.server.logins.users.keys); users != loginMaxKeys {
		t.Fatalf("the username table holds %d keys, want it full at %d", users, loginMaxKeys)
	}
	expectStatus(t, f.login("192.0.2.2", "admin", adminPassword), http.StatusTooManyRequests, "admin with the table full")
	for index := 0; index < 100; index++ {
		f.login(fmt.Sprintf("172.16.%d.%d", index>>8, index&255), fmt.Sprintf("over-%d", index), "wrong")
	}
	if ips, users := len(f.server.logins.ips.keys), len(f.server.logins.users.keys); ips > loginMaxKeys || users > loginMaxKeys || f.server.logins.users.order.Len() != users {
		t.Fatalf("tables hold %d addresses and %d usernames, cap %d", ips, users, loginMaxKeys)
	}
}

// A guessing run past the limit leaves one audit event per address per window,
// not one per refused attempt.
func TestRefusedSignInsAreAuditedOncePerAddress(t *testing.T) {
	f := newLoginFixture(t)
	for index := 0; index < loginFailuresPerUser; index++ {
		f.login("198.51.100.7", "admin", "wrong")
	}
	for index := 0; index < 50; index++ {
		f.login("198.51.100.7", "admin", "wrong")
		f.login("198.51.100.9", "admin", "wrong")
	}
	f.now = f.now.Add(loginWindow - time.Second)
	f.login("198.51.100.7", "admin", "wrong")

	var refused []string
	failed := 0
	for _, event := range f.memory.Audit() {
		switch event.Metadata["status"] {
		case "429":
			if !event.ByPerson() || event.Metadata[domain.AuditAttemptedUser] != "admin" {
				t.Errorf("a refusal is filed as %+v, want under People with the username", event)
			}
			refused = append(refused, strings.Split(event.SourceIP, ":")[0])
		case "401":
			failed++
		}
	}
	if failed != loginFailuresPerUser || strings.Join(refused, ",") != "198.51.100.9,198.51.100.7" {
		t.Fatalf("audited %d failures and refusals from %v, want %d and one refusal per address", failed, refused, loginFailuresPerUser)
	}
}
