package api

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/auth"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

const sessionCookie = "kv_session"

func (s *Server) sessionFromRequest(r *http.Request) (auth.Session, bool) {
	if s.sessions == nil {
		return auth.Session{}, false
	}
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return auth.Session{}, false
	}
	return s.sessions.Get(cookie.Value, time.Now().UTC())
}

// subjectFromRequest resolves the human subject: a valid session cookie takes
// precedence; the X-KloudView-Subject header is only honored in dev-header-auth.
func (s *Server) subjectFromRequest(r *http.Request) string {
	if session, ok := s.sessionFromRequest(r); ok {
		return session.Username
	}
	if s.devHeaderAuth {
		return r.Header.Get("X-KloudView-Subject")
	}
	return ""
}

// secureCookies reports whether the browser reached the console over https, in
// which case the session cookie is marked Secure so it never goes back out
// over plain http. It reads the scheme the same way the origin check does, so
// a TLS proxy in front is accounted for exactly once.
//
// Not unconditional: a console still served over http would set a cookie the
// browser then refuses to send back, and nobody could sign in.
func (s *Server) secureCookies(r *http.Request) bool {
	return requestScheme(r, s.forwardedProtoTrusted(r)) == "https"
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   s.secureCookies(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.secureCookies(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	ip, username := loginIPKey(r.RemoteAddr), loginUserKey(input.Username)
	admission := s.logins.begin(ip, username)
	if admission.wait > 0 {
		name := auditName{attempted: input.Username, unrecorded: !admission.auditRefusal}
		// The answer is the same whatever the check finds: the account stays
		// locked, and only the audit log and the alert learn of it.
		if admission.lockedBy != nil {
			if user, ok := s.signInAccount(input.Username, input.Password); ok {
				name = auditName{actor: user.Username, lockedPasswordMatched: true}
				// Off the response path, so raising it does not time the answer.
				go s.raiseLockedPasswordAlert(user, ip, admission.lockedBy, time.Now().UTC())
			}
		}
		nameAudit(r, name)
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(admission.wait.Seconds()))))
		writeError(w, http.StatusTooManyRequests, "too_many_attempts", "too many failed sign-ins, try again later")
		return
	}
	user, ok := s.signInAccount(input.Username, input.Password)
	if !ok {
		nameAudit(r, auditName{attempted: input.Username})
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	}
	s.logins.succeeded(ip, username, admission.attempt)
	nameAudit(r, auditName{actor: user.Username})
	session := s.sessions.Create(user.ID, user.Username, time.Now().UTC())
	s.setSessionCookie(w, r, session.Token, session.ExpiresAt)
	writeJSON(w, http.StatusOK, map[string]any{"user": user.Public()})
}

// signInAccount returns the active account username names if password is its
// own. It checks one bcrypt hash whatever it finds, a decoy when there is no
// active account, so how long it takes does not say whether one exists.
func (s *Server) signInAccount(username, password string) (domain.User, bool) {
	user, ok := s.store.UserByUsername(username)
	if !ok || user.Status != "active" {
		s.checkPassword(auth.DecoyHash, password)
		return domain.User{}, false
	}
	return user, s.checkPassword(user.PasswordHash, password)
}

const lockedPasswordAlertPrefix = "alert-locked-password-"

// raiseLockedPasswordAlert reports the correct password for a locked account
// arriving from an address foreign to it. One alert stays open per account;
// a later match only moves its update time, and the audit log keeps each one.
func (s *Server) raiseLockedPasswordAlert(user domain.User, ip string, lockedBy []string, now time.Time) {
	s.lockedPasswordMu.Lock()
	defer s.lockedPasswordMu.Unlock()
	prefix := lockedPasswordAlertPrefix + user.ID + "-"
	for _, alert := range s.store.ListAlerts() {
		if strings.HasPrefix(alert.ID, prefix) && alert.Status != "resolved" {
			alert.UpdatedAt = now
			s.store.PutAlert(alert)
			return
		}
	}
	alert := s.store.PutAlert(domain.Alert{
		ID:       fmt.Sprintf("%s%d", prefix, now.UnixNano()),
		Name:     "Correct password for locked account " + user.Username,
		Severity: "critical",
		Status:   "firing",
		Summary: fmt.Sprintf("%s is locked after failed sign-ins from %s, and its correct password came from %s, which neither failed nor signed in to it before. "+
			"The password has probably leaked: change it and look for this address in the audit log. The sign-in was refused and no session was created.",
			user.Username, strings.Join(lockedBy, ", "), ip),
		StartedAt: now,
		UpdatedAt: now,
	})
	s.processAlertEvent(alert, "firing")
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if session, ok := s.sessionFromRequest(r); ok {
		nameAudit(r, auditName{actor: session.Username})
	}
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		s.sessions.Delete(cookie.Value)
	}
	s.clearSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	if session, ok := s.sessionFromRequest(r); ok {
		user, _ := s.store.User(session.UserID)
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"source":        "session",
			"subject":       session.Username,
			"user":          user.Public(),
			"headerAuth":    s.devHeaderAuth,
			"scopePaths":    s.access.PathsForSubject(session.Username),
		})
		return
	}
	if s.devHeaderAuth {
		if subject := r.Header.Get("X-KloudView-Subject"); subject != "" {
			writeJSON(w, http.StatusOK, map[string]any{
				"authenticated": true,
				"source":        "header",
				"subject":       subject,
				"headerAuth":    true,
				"scopePaths":    s.access.PathsForSubject(subject),
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "headerAuth": s.devHeaderAuth})
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	items := s.store.ListUsers()
	safe := make([]domain.User, len(items))
	for i, u := range items {
		safe[i] = u.Public()
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": safe})
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		Password    string `json:"password"`
		Status      string `json:"status"`
	}
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	input.Username = strings.TrimSpace(input.Username)
	if input.Username == "" || len(input.Password) < 6 {
		writeError(w, http.StatusBadRequest, "invalid_user", "username is required and password must be at least 6 characters")
		return
	}
	// The audit log names agents and unauthenticated callers by these, so a
	// person holding one would have their actions filed as the machine's.
	if input.Username == domain.AuditActorAgent || input.Username == domain.AuditActorAnonymous {
		writeError(w, http.StatusBadRequest, "invalid_user", "username is reserved")
		return
	}
	if _, exists := s.store.UserByUsername(input.Username); exists {
		writeError(w, http.StatusConflict, "username_taken", "username already exists")
		return
	}
	hash, err := auth.HashPassword(input.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "hash_failed", "could not hash password")
		return
	}
	status := input.Status
	if status != "disabled" {
		status = "active"
	}
	now := time.Now().UTC()
	display := input.DisplayName
	if display == "" {
		display = input.Username
	}
	user := domain.User{ID: fmt.Sprintf("user-%d", now.UnixNano()), Username: input.Username, DisplayName: display, PasswordHash: hash, Status: status, CreatedAt: now, UpdatedAt: now}
	writeJSON(w, http.StatusCreated, s.store.PutUser(user).Public())
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	user, ok := s.store.User(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "user not found")
		return
	}
	var input struct {
		DisplayName     *string `json:"displayName"`
		Password        *string `json:"password"`
		CurrentPassword string  `json:"currentPassword"`
		Status          *string `json:"status"`
	}
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	// Changing your own password requires proving you know it, so a hijacked
	// session cannot lock the owner out. An administrator resetting somebody
	// else's password cannot supply it and is not asked for it.
	if input.Password != nil {
		if session, ok := s.sessionFromRequest(r); ok && session.UserID == user.ID {
			if !auth.CheckPassword(user.PasswordHash, input.CurrentPassword) {
				writeError(w, http.StatusUnauthorized, "invalid_credentials", "current password is incorrect")
				return
			}
		}
	}
	if input.Status != nil && *input.Status == "disabled" {
		if session, ok := s.sessionFromRequest(r); ok && session.UserID == user.ID {
			writeError(w, http.StatusConflict, "self_disable", "you cannot disable your own account")
			return
		}
	}
	if input.DisplayName != nil {
		user.DisplayName = strings.TrimSpace(*input.DisplayName)
	}
	if input.Password != nil {
		if len(*input.Password) < 6 {
			writeError(w, http.StatusBadRequest, "invalid_user", "password must be at least 6 characters")
			return
		}
		hash, err := auth.HashPassword(*input.Password)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "hash_failed", "could not hash password")
			return
		}
		user.PasswordHash = hash
	}
	if input.Status != nil && (*input.Status == "active" || *input.Status == "disabled") {
		user.Status = *input.Status
	}
	user.UpdatedAt = time.Now().UTC()
	updated := s.store.PutUser(user).Public()
	// A disabled account or an admin-forced password reset revokes active sessions.
	if user.Status == "disabled" || input.Password != nil {
		s.sessions.DeleteByUser(user.ID)
	}
	writeJSON(w, http.StatusOK, updated)
}

// updateMe is self-service: the session owner edits their own display name and
// password. A password change requires the correct current password.
func (s *Server) updateMe(w http.ResponseWriter, r *http.Request) {
	session, ok := s.sessionFromRequest(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "sign in to update your profile")
		return
	}
	user, ok := s.store.User(session.UserID)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "user not found")
		return
	}
	var input struct {
		DisplayName     *string `json:"displayName"`
		CurrentPassword string  `json:"currentPassword"`
		NewPassword     string  `json:"newPassword"`
	}
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if input.DisplayName != nil {
		name := strings.TrimSpace(*input.DisplayName)
		if name == "" {
			writeError(w, http.StatusBadRequest, "invalid_user", "display name cannot be empty")
			return
		}
		user.DisplayName = name
	}
	if input.NewPassword != "" {
		if !auth.CheckPassword(user.PasswordHash, input.CurrentPassword) {
			writeError(w, http.StatusUnauthorized, "invalid_credentials", "current password is incorrect")
			return
		}
		if len(input.NewPassword) < 6 {
			writeError(w, http.StatusBadRequest, "invalid_user", "new password must be at least 6 characters")
			return
		}
		if input.NewPassword == input.CurrentPassword {
			writeError(w, http.StatusBadRequest, "invalid_user", "new password must differ from the current password")
			return
		}
		hash, err := auth.HashPassword(input.NewPassword)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "hash_failed", "could not hash password")
			return
		}
		user.PasswordHash = hash
	}
	user.UpdatedAt = time.Now().UTC()
	updated := s.store.PutUser(user).Public()
	if input.NewPassword != "" {
		s.sessions.DeleteByUserExcept(user.ID, session.Token)
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if session, ok := s.sessionFromRequest(r); ok && session.UserID == id {
		writeError(w, http.StatusConflict, "self_delete", "you cannot delete your own account")
		return
	}
	if err := s.store.DeleteUser(id); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "user not found")
		return
	}
	s.sessions.DeleteByUser(id)
	w.WriteHeader(http.StatusNoContent)
}
