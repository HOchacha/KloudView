// Package auth provides local password hashing and in-memory session tokens
// for console (human) authentication. Sessions are intentionally ephemeral:
// a server restart invalidates them and users log in again.
//
// "Log in again" is cheap for an ordinary console and worth naming for this
// one, because the restart that matters here happens in the middle of a
// failover. The run itself is in PostgreSQL and carries on, but everybody
// signed in is signed out -- including whoever is about to answer a step that
// has handed over.
//
// Seen with the server killed during a promote: the run and its record
// survived, and a request for that record came back subject_required. What
// met it was a client still holding the cookie from before the restart, which
// is what a browser left open on the failover page is also holding. The run
// and every outcome are safe and the cost is a sign-in, which is seconds at a
// bad moment rather than a loss -- but it is a sign-in nobody is expecting at
// that moment, so docs/dr-failover.md states what survives a restart and what
// does not, where an operator reads it before the day rather than during it.
package auth

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// HashPassword returns a bcrypt hash suitable for storage.
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// CheckPassword reports whether password matches the stored bcrypt hash.
func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// DecoyHash is a hash of a random password nobody knows, made by HashPassword
// so it costs what a stored hash costs. Checking a password against it when
// there is no account to check keeps the time taken from saying so.
var DecoyHash = func() string {
	hash, err := HashPassword(randomToken())
	if err != nil {
		panic(err)
	}
	return hash
}()

type Session struct {
	Token     string
	UserID    string
	Username  string
	ExpiresAt time.Time
}

type SessionStore struct {
	mu       sync.Mutex
	sessions map[string]Session
	ttl      time.Duration
}

func NewSessionStore(ttl time.Duration) *SessionStore {
	return &SessionStore{sessions: map[string]Session{}, ttl: ttl}
}

func (s *SessionStore) TTL() time.Duration { return s.ttl }

// Create issues a new session for the user and returns it. now must be supplied
// by the caller so behavior stays deterministic and testable.
func (s *SessionStore) Create(userID, username string, now time.Time) Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := Session{Token: randomToken(), UserID: userID, Username: username, ExpiresAt: now.Add(s.ttl)}
	s.sessions[session.Token] = session
	return session
}

// Get returns the session for a token if it exists and has not expired.
func (s *SessionStore) Get(token string, now time.Time) (Session, bool) {
	if token == "" {
		return Session{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[token]
	if !ok {
		return Session{}, false
	}
	if now.After(session.ExpiresAt) {
		delete(s.sessions, token)
		return Session{}, false
	}
	return session, true
}

func (s *SessionStore) Delete(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, token)
}

// DeleteByUser removes every session belonging to a user (used on disable/delete).
func (s *SessionStore) DeleteByUser(userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for token, session := range s.sessions {
		if session.UserID == userID {
			delete(s.sessions, token)
		}
	}
}

// DeleteByUserExcept revokes a user's sessions except keepToken (used on
// self password change so a changed credential logs out every other device).
func (s *SessionStore) DeleteByUserExcept(userID, keepToken string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for token, session := range s.sessions {
		if session.UserID == userID && token != keepToken {
			delete(s.sessions, token)
		}
	}
}

func randomToken() string {
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
