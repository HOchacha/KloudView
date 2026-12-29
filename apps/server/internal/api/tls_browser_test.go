package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/auth"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// A console behind a TLS proxy reaches the server over plain http, so the
// scheme the browser used is only knowable from the forwarded header. These
// tests go through Handler() so the same scheme reading serves the origin
// check, the cookie and HSTS.
func consoleWithUser(t *testing.T) http.Handler {
	t.Helper()
	memory := store.NewMemory()
	hash, err := auth.HashPassword("operator-password")
	if err != nil {
		t.Fatal(err)
	}
	memory.PutUser(domain.User{ID: "user-ops", Username: "ops", PasswordHash: hash, Status: "active", CreatedAt: time.Now().UTC()})
	return New(memory, "token", "").Handler()
}

func signIn(t *testing.T, handler http.Handler, proto string) *http.Cookie {
	t.Helper()
	response := serve(handler, http.MethodPost, "/api/v1/auth/login", `{"username":"ops","password":"operator-password"}`, func(r *http.Request) {
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
	})
	if response.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", response.Code, response.Body.String())
	}
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == sessionCookie {
			return cookie
		}
	}
	t.Fatal("login set no session cookie")
	return nil
}

// Over https the session cookie must be Secure, or a single http request to
// the same host hands the session to anyone on the path. Over http it must not
// be, or the browser keeps the cookie it was just given to itself and nobody
// can sign in.
func TestSessionCookieIsSecureOnlyOverHTTPS(t *testing.T) {
	handler := consoleWithUser(t)
	if cookie := signIn(t, handler, "https"); !cookie.Secure {
		t.Fatal("the session cookie is not Secure over https")
	}
	if cookie := signIn(t, handler, ""); cookie.Secure {
		t.Fatal("the session cookie is Secure over plain http, so signing in cannot work")
	}
	// Signing out has to clear the same cookie: a Secure attribute that
	// disagrees leaves the browser holding a second one.
	for _, proto := range []string{"https", ""} {
		response := serve(handler, http.MethodPost, "/api/v1/auth/logout", "", func(r *http.Request) {
			if proto != "" {
				r.Header.Set("X-Forwarded-Proto", proto)
			}
		})
		for _, cookie := range response.Result().Cookies() {
			if cookie.Name == sessionCookie && cookie.Secure != (proto == "https") {
				t.Fatalf("X-Forwarded-Proto %q: cleared cookie Secure = %v", proto, cookie.Secure)
			}
		}
	}
}

func TestHSTSIsSentOnlyOverHTTPS(t *testing.T) {
	handler := consoleWithUser(t)
	for _, want := range []struct {
		proto, header string
	}{
		{"https", hstsMaxAge},
		{"http", ""},
		{"", ""},
	} {
		response := serve(handler, http.MethodGet, "/healthz", "", func(r *http.Request) {
			if want.proto != "" {
				r.Header.Set("X-Forwarded-Proto", want.proto)
			}
		})
		if got := response.Header().Get("Strict-Transport-Security"); got != want.header {
			t.Fatalf("X-Forwarded-Proto %q: Strict-Transport-Security = %q, want %q", want.proto, got, want.header)
		}
	}
}
