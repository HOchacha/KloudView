package api

import (
	"container/list"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Sign-in failure limits. A caller past either limit is refused with 429 before
// the password is checked, until enough of its failures age out of the window.
const (
	loginWindow          = 10 * time.Minute
	loginFailuresPerIP   = 20
	loginFailuresPerUser = 10
	// loginMaxKeys bounds each table. Holding one more key evicts the one that
	// failed least recently, so freeing a key an attacker is using takes
	// loginMaxKeys fresher failures from other keys, each paid for against the
	// other table's limit.
	loginMaxKeys = 10000
)

// loginLimiter counts failed sign-ins by source address and by username.
type loginLimiter struct {
	mu    sync.Mutex
	now   func() time.Time
	ips   *failureTable
	users *failureTable
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{
		now:   time.Now,
		ips:   newFailureTable(loginFailuresPerIP),
		users: newFailureTable(loginFailuresPerUser),
	}
}

// begin admits an attempt or says how long to wait. An admitted attempt counts
// as a failure from the start, so concurrent guesses cannot all pass the check
// before any of them is counted; succeeded takes it back. A refusal is audited
// once per address per window.
func (l *loginLimiter) begin(ip, user string) (attempt time.Time, wait time.Duration, auditRefusal bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	wait = max(l.ips.wait(ip, now), l.users.wait(user, now))
	if wait > 0 {
		source := l.ips.entry(ip, now)
		auditRefusal = now.Sub(source.refusalAudited) >= loginWindow
		if auditRefusal {
			source.refusalAudited = now
		}
		return time.Time{}, wait, auditRefusal
	}
	l.ips.record(ip, now)
	l.users.record(user, now)
	return now, 0, false
}

// succeeded clears the username's failures and takes back the address's count
// for this attempt.
func (l *loginLimiter) succeeded(ip, user string, attempt time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.users.remove(user)
	l.ips.forget(ip, attempt)
}

type failureLog struct {
	key string
	// failures is oldest first and at most the table's limit long.
	failures       []time.Time
	refusalAudited time.Time
}

// failureTable keeps its keys least recently failed first.
type failureTable struct {
	limit int
	keys  map[string]*list.Element
	order *list.List
}

func newFailureTable(limit int) *failureTable {
	return &failureTable{limit: limit, keys: map[string]*list.Element{}, order: list.New()}
}

func (t *failureTable) wait(key string, now time.Time) time.Duration {
	element, ok := t.keys[key]
	if !ok {
		return 0
	}
	failures := element.Value.(*failureLog).failures
	if len(failures) < t.limit {
		return 0
	}
	return max(failures[0].Add(loginWindow).Sub(now), 0)
}

// entry finds or adds the key, evicting what has aged out of the window and,
// when the table is still full, the key that failed least recently.
func (t *failureTable) entry(key string, now time.Time) *failureLog {
	if element, ok := t.keys[key]; ok {
		return element.Value.(*failureLog)
	}
	for front := t.order.Front(); front != nil; front = t.order.Front() {
		oldest := front.Value.(*failureLog)
		if len(t.keys) < loginMaxKeys && !oldest.expired(now) {
			break
		}
		t.remove(oldest.key)
	}
	log := &failureLog{key: key}
	t.keys[key] = t.order.PushBack(log)
	return log
}

func (t *failureTable) record(key string, now time.Time) {
	log := t.entry(key, now)
	log.failures = append(log.failures, now)
	if extra := len(log.failures) - t.limit; extra > 0 {
		log.failures = append(log.failures[:0], log.failures[extra:]...)
	}
	t.order.MoveToBack(t.keys[key])
}

func (t *failureTable) forget(key string, at time.Time) {
	if element, ok := t.keys[key]; ok {
		log := element.Value.(*failureLog)
		for index, failure := range log.failures {
			if failure.Equal(at) {
				log.failures = append(log.failures[:index], log.failures[index+1:]...)
				return
			}
		}
	}
}

func (t *failureTable) remove(key string) {
	if element, ok := t.keys[key]; ok {
		t.order.Remove(element)
		delete(t.keys, key)
	}
}

func (l *failureLog) expired(now time.Time) bool {
	cutoff := now.Add(-loginWindow)
	newest := l.refusalAudited
	if len(l.failures) > 0 && l.failures[len(l.failures)-1].After(newest) {
		newest = l.failures[len(l.failures)-1]
	}
	return newest.Before(cutoff)
}

// loginIPKey is the connection's own address. Forwarding headers are never
// read: the server takes connections directly, and any client can write them.
// An IPv6 client is keyed by its /64, which one host usually holds whole.
func loginIPKey(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	addr = addr.Unmap().WithZone("")
	if addr.Is4() {
		return addr.String()
	}
	prefix, _ := addr.Prefix(64)
	return prefix.String()
}

// loginUserKey matches usernames the way sign-in looks them up, bounded so a
// stranger cannot store long keys.
func loginUserKey(username string) string {
	key := strings.ToValidUTF8(strings.ToLower(strings.TrimSpace(username)), "")
	if runes := []rune(key); len(runes) > maxAttemptedUser {
		key = string(runes[:maxAttemptedUser])
	}
	return key
}
