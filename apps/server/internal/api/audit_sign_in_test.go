package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/auth"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// Sign-in and sign-out run without a session, so the request names no one.
// The audit log names who signed in or out, keeps a refused attempt anonymous
// with the username it gave, and files both under People.
func TestSignInAndOutAreAuditedUnderTheAccountTheyName(t *testing.T) {
	memory := store.NewMemory()
	hash, err := auth.HashPassword("original-password")
	if err != nil {
		t.Fatal(err)
	}
	memory.PutUser(domain.User{ID: "user-ops", Username: "ops", PasswordHash: hash, Status: "active", CreatedAt: time.Now().UTC()})
	handler := New(memory, "token", "").Handler()

	login := serve(handler, http.MethodPost, "/api/v1/auth/login", `{"username":"ops","password":"original-password"}`, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", login.Code, login.Body.String())
	}
	serve(handler, http.MethodPost, "/api/v1/auth/logout", "", func(r *http.Request) {
		for _, cookie := range login.Result().Cookies() {
			r.AddCookie(cookie)
		}
	})
	serve(handler, http.MethodPost, "/api/v1/auth/login", `{"username":"  ops ","password":"guessed-secret"}`, nil)
	serve(handler, http.MethodPost, "/api/v1/auth/login", `{"username":"","password":"guessed-secret"}`, nil)
	serve(handler, http.MethodPost, "/api/v1/auth/login", `{"username":"`+strings.Repeat("x", 500)+`","password":"guessed-secret"}`, nil)

	events := memory.Audit()
	var lines []string
	for _, event := range events {
		encoded, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), "password") {
			t.Errorf("an audit event holds the password: %s", encoded)
		}
		lines = append(lines, event.Actor+" "+event.Target+" "+event.Result+" attempted="+event.Metadata[domain.AuditAttemptedUser])
	}
	// Newest first.
	want := []string{
		"anonymous /api/v1/auth/login failed attempted=" + strings.Repeat("x", maxAttemptedUser),
		"anonymous /api/v1/auth/login failed attempted=",
		"anonymous /api/v1/auth/login failed attempted=ops",
		"ops /api/v1/auth/logout succeeded attempted=",
		"ops /api/v1/auth/login succeeded attempted=",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("audit:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}

	// People holds every attempt that named an account; the nameless one is the machine's.
	page, err := memory.AuditPage(context.Background(), store.AuditQuery{Actor: "people", Limit: 100, Visible: func(store.AuditKey) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	var people []string
	for _, event := range page.Items {
		people = append(people, event.Actor+" "+event.Target+" "+event.Result+" attempted="+event.Metadata[domain.AuditAttemptedUser])
	}
	wantPeople := append(append([]string{}, want[0]), want[2:]...)
	if strings.Join(people, "\n") != strings.Join(wantPeople, "\n") {
		t.Fatalf("people:\n%s\nwant:\n%s", strings.Join(people, "\n"), strings.Join(wantPeople, "\n"))
	}
}
