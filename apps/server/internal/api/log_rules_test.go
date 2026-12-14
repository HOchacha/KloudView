package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

func TestALogCountIsCountedOverOneMinuteToADay(t *testing.T) {
	rule := func(metric, duration string, threshold float64) domain.AlertRule {
		return domain.AlertRule{Name: "r", Metric: metric, Operator: ">", Threshold: threshold, Duration: duration, Severity: "warning"}
	}
	for _, metric := range []string{"log_emerg", "log_alert", "log_crit", "log_err", "log_warning", "log_notice", "log_info", "log_debug", "log_auth_failures", "log_kernel_io_errors"} {
		if err := validateAlertRule(rule(metric, "5m", 10)); err != nil {
			t.Errorf("%s over 5m was refused: %v", metric, err)
		}
	}
	for _, duration := range []string{"0s", "30s", "25h"} {
		if err := validateAlertRule(rule("log_err", duration, 10)); err == nil {
			t.Errorf("log_err over %s was accepted", duration)
		}
	}
	for _, metric := range []string{"log_", "log_errors", "log_container_err"} {
		if err := validateAlertRule(rule(metric, "5m", 10)); err == nil {
			t.Errorf("%q was accepted", metric)
		}
	}
}

// logRuleHarness is an enrolled node, a way to post its log reports, and a way
// to read the alerts that fired.
type logRuleHarness struct {
	t                           *testing.T
	handler                     http.Handler
	agentID, nodeID, credential string
}

func newLogRuleHarness(t *testing.T) logRuleHarness {
	handler, agentID, nodeID, credential := logHandler(t)
	return logRuleHarness{t, handler, agentID, nodeID, credential}
}

func (h logRuleHarness) rule(body string) {
	h.t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/alert-rules", strings.NewReader(body))
	authorize(request)
	recorder := httptest.NewRecorder()
	h.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusCreated {
		h.t.Fatalf("rule %s: %d %s", body, recorder.Code, recorder.Body.String())
	}
}

func (h logRuleHarness) report(to time.Time, counters string, lines ...map[string]any) {
	h.t.Helper()
	body, err := json.Marshal(map[string]any{"nodeId": h.nodeID, "from": to.Add(-10 * time.Second), "to": to, "counters": json.RawMessage(counters), "lines": lines})
	if err != nil {
		h.t.Fatal(err)
	}
	if code := postLogs(h.t, h.handler, h.agentID, h.credential, string(body)); code != http.StatusAccepted {
		h.t.Fatalf("report status %d", code)
	}
}

// held has the server hold the node's reports for the past span, as it has
// once it has been running that long.
func (h logRuleHarness) held(span time.Duration) {
	h.t.Helper()
	h.report(time.Now().UTC().Add(-span-time.Minute), `{}`)
}

func (h logRuleHarness) firing() map[string]string {
	h.t.Helper()
	var body struct{ Items []domain.Alert }
	if err := json.Unmarshal([]byte(getBody(h.t, h.handler, "/api/v1/alerts")), &body); err != nil {
		h.t.Fatal(err)
	}
	firing := map[string]string{}
	for _, alert := range body.Items {
		if alert.Status == "firing" {
			firing[alert.Name] = alert.Summary
		}
	}
	return firing
}

func line(unit, message string, priority, repeat int) map[string]any {
	return map[string]any{"at": time.Now().UTC(), "priority": priority, "unit": unit, "message": message, "repeat": repeat}
}

// A burst of errors fires as soon as the count over the duration crosses the
// threshold, without being held for the duration again; errors older than the
// duration do not count.
func TestALogCountRuleFiresOnTheCountOverItsDuration(t *testing.T) {
	h := newLogRuleHarness(t)
	h.rule(`{"name":"Error burst","metric":"log_err","operator":">=","threshold":5,"duration":"5m","severity":"critical","enabled":true}`)
	now := time.Now().UTC()
	h.report(now.Add(-10*time.Minute), `{"err":50}`)
	if firing := h.firing(); len(firing) != 0 {
		t.Fatalf("errors older than the duration fired: %v", firing)
	}
	h.report(now.Add(-2*time.Minute), `{"err":3,"info":400}`)
	if firing := h.firing(); len(firing) != 0 {
		t.Fatalf("3 errors fired a rule at 5: %v", firing)
	}
	h.report(now, `{"err":2}`)
	summary, fired := h.firing()["Error burst"]
	if !fired {
		t.Fatal("5 errors within 5 minutes did not fire")
	}
	if !strings.Contains(summary, "observed 5") {
		t.Fatalf("summary %q does not say what was counted", summary)
	}
}

// One failed SSH password is written by sshd and by PAM; it counts once. A
// folded repeat counts as many times as it happened, and PAM's line counts for
// the other senders.
func TestFailedLoginsAreCountedOncePerAttempt(t *testing.T) {
	h := newLogRuleHarness(t)
	h.rule(`{"name":"Login failures","metric":"log_auth_failures","operator":">=","threshold":6,"duration":"10m","severity":"warning","enabled":true}`)
	h.held(10 * time.Minute)
	h.report(time.Now().UTC(), `{"warning":1,"notice":4}`,
		line("sshd", "Failed password for invalid user admin from 203.0.113.9 port 4242 ssh2", 6, 2),
		line("sshd", "pam_unix(sshd:auth): authentication failure; logname= uid=0 euid=0 tty=ssh ruser= rhost=203.0.113.9", 5, 2),
		line("sshd", "Accepted publickey for ops from 198.51.100.4 port 50022 ssh2", 6, 0),
		line("sudo", "pam_unix(sudo:auth): authentication failure; logname=ops uid=1000 euid=0 tty=/dev/pts/0 ruser=ops rhost=  user=ops", 5, 1),
	)
	if firing := h.firing(); len(firing) != 0 {
		t.Fatalf("5 failed attempts fired a rule at 6: %v", firing)
	}
	h.report(time.Now().UTC(), `{"warning":1}`, line("su", "pam_unix(su:auth): authentication failure; logname=ops uid=1000 euid=0 tty=pts/0 ruser=ops rhost=  user=root", 5, 0))
	if _, fired := h.firing()["Login failures"]; !fired {
		t.Fatal("the sixth failed login did not fire")
	}
}

func TestKernelIOErrorsAreCountedFromKernelLines(t *testing.T) {
	h := newLogRuleHarness(t)
	h.rule(`{"name":"Disk I/O","metric":"log_kernel_io_errors","operator":">","threshold":0,"duration":"1m","severity":"critical","enabled":true}`)
	h.held(time.Minute)
	h.report(time.Now().UTC(), `{"err":1}`, line("smartd", "Device: /dev/sda, I/O error reading SMART data", 3, 0))
	if firing := h.firing(); len(firing) != 0 {
		t.Fatalf("a line from another sender fired: %v", firing)
	}
	h.report(time.Now().UTC(), `{"err":1}`, line("kernel", "blk_update_request: I/O error, dev sdb, sector 2048 op 0x0:(READ)", 3, 0))
	if _, fired := h.firing()["Disk I/O"]; !fired {
		t.Fatal("a kernel I/O error did not fire")
	}
}

// A sample that happens to carry a value named like a log count does not
// drive the rule; only log reports do.
func TestALogCountRuleIgnoresSamples(t *testing.T) {
	h := newLogRuleHarness(t)
	h.rule(`{"name":"Error burst","metric":"log_err","operator":">","threshold":1,"duration":"1m","severity":"warning","enabled":true}`)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+h.agentID+"/metrics", strings.NewReader(`{"resourceId":"`+h.nodeID+`","cpu":5,"values":{"log_err":99}}`))
	request.Header.Set("Authorization", "Bearer "+h.credential)
	recorder := httptest.NewRecorder()
	h.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("metric status %d %s", recorder.Code, recorder.Body.String())
	}
	if firing := h.firing(); len(firing) != 0 {
		t.Fatalf("a sample fired a log count rule: %v", firing)
	}
}

// Right after a start the server has held a node's reports for less than a
// rule's duration. The count is unknown until it has: the minutes since the
// start are not the count over the duration, and a rule on "fewer than" would
// fire on the minutes it never saw.
func TestALogCountIsUnknownUntilTheServerHeldTheWholeDuration(t *testing.T) {
	h := newLogRuleHarness(t)
	h.rule(`{"name":"Journal went quiet","metric":"log_info","operator":"<","threshold":1,"duration":"1h","severity":"warning","enabled":true}`)
	now := time.Now().UTC()
	h.report(now, `{"err":1}`)
	if firing := h.firing(); len(firing) != 0 {
		t.Fatalf("ten seconds of reports fired a rule over an hour: %v", firing)
	}
	// Held since before the hour began, the hour's count is known: no info.
	h.report(now.Add(-61*time.Minute), `{}`)
	h.report(now, `{"err":1}`)
	if summary, fired := h.firing()["Journal went quiet"]; !fired || !strings.Contains(summary, "observed 0") {
		t.Fatalf("an hour without info did not fire: %q", summary)
	}
}

// Anyone on the node can raise the failed-login count, and lines the agent's
// rate cap dropped never reach it. The rule form's hint says both.
func TestTheFailedLoginHintSaysWhatTheCountCannotProve(t *testing.T) {
	reading, ok := domain.LookupMetric("log_auth_failures")
	if !ok {
		t.Fatal("log_auth_failures is not in the catalog")
	}
	for _, caveat := range []string{"logger", "rate cap"} {
		if !strings.Contains(reading.Hint, caveat) {
			t.Errorf("hint %q does not mention %s", reading.Hint, caveat)
		}
	}
}
