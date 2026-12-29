package api

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

func stableID(prefix, value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.NewReplacer(" ", "-", ".", "-", "_", "-").Replace(value)
	return prefix + "-" + value
}

func readJSON(r *http.Request, target any) error {
	return readJSONLimit(r, target, 1<<20)
}

// readJSONLimit is for endpoints that legitimately carry bulk. A body past the
// limit fails to parse rather than being silently truncated.
func readJSONLimit(r *http.Request, target any, limit int64) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, limit))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

// readJSONNumbers decodes into an untyped map without routing numbers through
// float64. Inventory identifiers and byte counters are only ever stringified,
// and float64 formats values at or above 1e6 in scientific notation and loses
// precision above 2^53. json.Number keeps the literal as sent.
func readJSONNumbers(r *http.Request, target any, limit int64) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, limit))
	decoder.UseNumber()
	return decoder.Decode(target)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func (s *Server) require(resource, action string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		subject := s.subjectFromRequest(r)
		if subject == "" {
			writeError(w, http.StatusUnauthorized, "subject_required", "authentication is required")
			return
		}
		decision := s.access.Evaluate(access.Request{SubjectID: subject, Resource: resource, Action: action, ResourcePath: r.Header.Get("X-KloudView-Scope")})
		if !decision.Allowed {
			writeError(w, http.StatusForbidden, "access_denied", decision.Reason)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// agentAudit is what the audit log keeps of an agent route once the agent's
// credential is accepted. Every agent route names one where it is registered.
// A refused credential, and any request from a person or nobody, is always
// recorded whatever the class.
type agentAudit int

const (
	// agentAction is recorded every time: completing an operation or a
	// terminal command is the end of something a person started.
	agentAction agentAudit = iota
	// agentPoll is recorded unless it found nothing to do (204). A poll that
	// hands out work is the start of something.
	agentPoll
	// agentTelemetry is recorded only when it fails. Each agent reports every
	// few seconds, and recorded, the reports push what people did out of the log.
	agentTelemetry
)

func (class agentAudit) records(status int) bool {
	switch class {
	case agentPoll:
		return status != http.StatusNoContent
	case agentTelemetry:
		return status >= 400
	default:
		return true
	}
}

func (s *Server) requireAgentKey(class agentAudit, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agentID := r.PathValue("id")
		credential := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if agentID == "" {
			writeError(w, http.StatusUnauthorized, "agent_authentication_failed", "valid agent credential is required")
			return
		}
		agent, _ := s.store.Agent(agentID)
		if s.matchAgentCredential(agent, agentID, credential) == credentialNone {
			writeError(w, http.StatusUnauthorized, "agent_authentication_failed", "valid agent credential is required")
			return
		}
		acceptAgentCredential(r, class)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) agentCredential(agentID string) string {
	mac := hmac.New(sha256.New, []byte(s.credentialKey))
	mac.Write([]byte(agentID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Server) cors(next http.Handler) http.Handler {
	allowedOrigin := os.Getenv("KLOUDVIEW_CORS_ORIGIN")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && origin != allowedOrigin && !sameOrigin(origin, r, s.forwardedProtoTrusted(r)) {
			writeError(w, http.StatusForbidden, "origin_denied", "cross-origin request is not allowed")
			return
		}
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-KloudView-Subject, X-KloudView-Scope")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sameOrigin(origin string, r *http.Request, readForwarded bool) bool {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host != r.Host {
		return false
	}
	return strings.EqualFold(parsed.Scheme, requestScheme(r, readForwarded))
}

// forwardedProtoTrusted says whether this request's X-Forwarded-Proto may be
// read. Once KLOUDVIEW_TRUSTED_PROXIES names the proxies, only theirs is.
// Without it every request's is, as before: a browser page cannot set the
// header without a preflight, so gating it would only blank the console
// behind proxies nobody has listed yet.
func (s *Server) forwardedProtoTrusted(r *http.Request) bool {
	return len(s.trustedProxies) == 0 || s.fromTrustedProxy(r)
}

// requestScheme is the scheme the browser used, which is not the scheme the
// server was reached on when a proxy terminates TLS in front of it. Reading
// r.TLS alone rejects every same-origin request behind such a proxy.
//
// A cross-origin caller cannot exploit the header: setting it makes the request
// preflighted, and the preflight carries the real Origin and is refused.
func requestScheme(r *http.Request, readForwarded bool) string {
	if forwarded := r.Header.Get("X-Forwarded-Proto"); readForwarded && forwarded != "" {
		scheme, _, _ := strings.Cut(forwarded, ",")
		return strings.ToLower(strings.TrimSpace(scheme))
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

// hstsMaxAge is a year, the value a browser is expected to be told. It only
// ever applies to a console served over https: sent over plain http it would
// be ignored by the browser and, where it was not, would lock operators out of
// a console that has no https to go to.
const hstsMaxAge = "max-age=31536000"

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; font-src 'self' https://fonts.gstatic.com; connect-src 'self' http: ws: wss:; img-src 'self' data:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		// The same scheme the origin check and the session cookie read, so a
		// TLS proxy in front is accounted for in one place.
		if requestScheme(r, s.forwardedProtoTrusted(r)) == "https" {
			w.Header().Set("Strict-Transport-Security", hstsMaxAge)
		}
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

// Agent credential acceptance, set by requireAgentKey and read by requestLog
// after the handler has run.
type agentAuthKey struct{}

type agentAuth struct {
	accepted bool
	class    agentAudit
}

func acceptAgentCredential(r *http.Request, class agentAudit) {
	if holder, ok := r.Context().Value(agentAuthKey{}).(*agentAuth); ok {
		holder.accepted = true
		holder.class = class
	}
}

func acceptedAgent(r *http.Request) (*agentAuth, bool) {
	holder, ok := r.Context().Value(agentAuthKey{}).(*agentAuth)
	return holder, ok && holder.accepted
}

// readOnlyKey marks a request whose route answers a question and changes
// nothing, set by readOnly and read by requestLog after the handler has run.
type readOnlyKey struct{}

// readOnly registers a POST that only reads: the console asks access/evaluate
// about every action it can show, on every render. Recorded, one open browser
// fills people's audit cap with questions and pushes out what people did. A
// refused or failed call is still recorded.
func readOnly(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if marked, ok := r.Context().Value(readOnlyKey{}).(*bool); ok {
			*marked = true
		}
		next.ServeHTTP(w, r)
	})
}

// egressKey marks a request whose route hands data out of KloudView, set by
// egress and read by requestLog after the handler has run.
type egressKey struct{}

// egress registers a GET that exports data. Reads are not audited, but an
// export is data leaving the system, so who took what, and for which period,
// is recorded like a change. The query is kept because it says what was taken.
func egress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if marked, ok := r.Context().Value(egressKey{}).(*bool); ok {
			*marked = true
		}
		next.ServeHTTP(w, r)
	})
}

// auditQueryLimit caps the query an export's audit event keeps. The caller
// writes the query, and the coverage export's expected list can be as long
// as a URL may be, so without a cap one request could bloat an audit row.
const auditQueryLimit = 1024

// auditCut keeps the first limit bytes of a value, cut on a character
// boundary, and says how long the whole value was.
func auditCut(raw string, limit int) string {
	if len(raw) <= limit {
		return raw
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(raw[cut]) {
		cut--
	}
	return raw[:cut] + fmt.Sprintf("...[truncated, %d bytes]", len(raw))
}

func exported(r *http.Request) bool {
	marked, ok := r.Context().Value(egressKey{}).(*bool)
	return ok && *marked
}

// auditNameKey carries who an event is about when the request itself names no
// one: sign-in and sign-out run without a session, so the handler that checked
// the credential says whose they were. requestLog reads it after the handler.
type auditNameKey struct{}

type auditName struct {
	// actor signed in or out.
	actor string
	// attempted is the username a refused sign-in gave.
	attempted string
	// unrecorded keeps the request out of the audit log.
	unrecorded bool
	// lockedPasswordMatched marks a refusal of a locked account that gave its
	// correct password.
	lockedPasswordMatched bool
}

// maxAttemptedUser bounds what a stranger can write into the audit log.
const maxAttemptedUser = 64

func nameAudit(r *http.Request, name auditName) {
	if holder, ok := r.Context().Value(auditNameKey{}).(*auditName); ok {
		name.attempted = strings.ToValidUTF8(strings.TrimSpace(name.attempted), "")
		if runes := []rune(name.attempted); len(runes) > maxAttemptedUser {
			name.attempted = string(runes[:maxAttemptedUser])
		}
		*holder = name
	}
}

func (s *Server) requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		writer := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		ctx := context.WithValue(r.Context(), agentAuthKey{}, &agentAuth{})
		ctx = context.WithValue(ctx, egressKey{}, new(bool))
		ctx = context.WithValue(ctx, readOnlyKey{}, new(bool))
		named := new(auditName)
		r = r.WithContext(context.WithValue(ctx, auditNameKey{}, named))
		next.ServeHTTP(writer, r)
		if !named.unrecorded && shouldAudit(r, writer.status) {
			actor := cmp.Or(named.actor, s.subjectFromRequest(r))
			metadata := map[string]string{"status": fmt.Sprintf("%d", writer.status)}
			if exported(r) {
				metadata["query"] = auditCut(r.URL.RawQuery, auditQueryLimit)
			}
			if named.attempted != "" {
				metadata[domain.AuditAttemptedUser] = named.attempted
			}
			if named.lockedPasswordMatched {
				metadata[domain.AuditLockedPasswordMatched] = "true"
			}
			if actor == "" {
				// Agent only where a credential was accepted; anything else is anonymous.
				_, accepted := acceptedAgent(r)
				if agent, ok := s.store.Agent(r.PathValue("id")); ok && accepted {
					actor = domain.AuditActorAgent
					metadata["resourceId"] = agent.NodeID
				} else {
					actor = domain.AuditActorAnonymous
				}
			} else if writer.status != http.StatusUnauthorized && writer.status != http.StatusForbidden {
				metadata["scope"] = r.Header.Get("X-KloudView-Scope")
			}
			result := "succeeded"
			if writer.status >= 400 {
				result = "failed"
			}
			s.audit.AddAudit(domain.AuditEvent{ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(), Actor: actor, Action: r.Method, Target: r.URL.Path, Result: result, SourceIP: r.RemoteAddr, Metadata: metadata})
		}
		slog.Info("request", "method", r.Method, "path", r.URL.Path, "duration", time.Since(started))
	})
}

func shouldAudit(r *http.Request, status int) bool {
	if exported(r) {
		return true
	}
	if r.Method == http.MethodGet || r.Method == http.MethodOptions || !strings.HasPrefix(r.URL.Path, "/api/v1/") {
		return false
	}
	if agent, ok := acceptedAgent(r); ok {
		return agent.class.records(status)
	}
	if marked, ok := r.Context().Value(readOnlyKey{}).(*bool); ok && *marked {
		return status >= 400
	}
	return true
}
