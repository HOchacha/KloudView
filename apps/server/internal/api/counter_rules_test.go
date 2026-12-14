package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// An "increased" rule on a container counter fires when the counter rose since
// the previous sample, and never on the first sample or on a counter that went
// down because the container restarted.
func TestAnIncreasedRuleFiresOnARiseOnly(t *testing.T) {
	runtimeID := "d4a3340c5323"
	handler, agentID, nodeID, credential := containerHandler(t, runtimeID)
	send := func(method, path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		authorize(request)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	if got := send(http.MethodPost, "/api/v1/alert-rules", `{"name":"OOM","metric":"oom_kills","operator":"increased","threshold":0,"duration":"0s","severity":"critical","enabled":true}`); got.Code != http.StatusCreated {
		t.Fatalf("increased rule on oom_kills = %d %s", got.Code, got.Body.String())
	}
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	sample := func(minute int, kills int) {
		t.Helper()
		body := `{"nodeId":"` + nodeID + `","timestamp":"` + start.Add(time.Duration(minute)*time.Minute).Format(time.RFC3339) +
			`","items":[{"id":"` + runtimeID + `","cpuPercent":1,"memoryPercent":1,"oomKills":` + strconv.Itoa(kills) + `}]}`
		if got := postContainerMetrics(t, handler, agentID, credential, body); got.Code != http.StatusAccepted {
			t.Fatalf("sample = %d %s", got.Code, got.Body.String())
		}
	}
	status := func() string {
		var body struct{ Items []domain.Alert }
		if err := json.Unmarshal(send(http.MethodGet, "/api/v1/alerts", "").Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Items) == 0 {
			return "none"
		}
		return body.Items[0].Status
	}

	// A container that had already been killed twice before KloudView first saw it.
	sample(0, 2)
	if got := status(); got != "none" {
		t.Fatalf("on the first sample the alert is %q: there is nothing to compare with", got)
	}
	sample(1, 2)
	if got := status(); got != "none" {
		t.Fatalf("with no new kill the alert is %q", got)
	}
	sample(2, 3)
	if got := status(); got != "firing" {
		t.Fatalf("after a new kill the alert is %q, want firing", got)
	}
	sample(3, 3)
	if got := status(); got != "resolved" {
		t.Fatalf("with no further kill the alert is %q, want resolved", got)
	}
	// The container restarted and its counter began again from 0, then 1: the
	// drop is a reset, not a rise, and a reset never fires.
	sample(4, 1)
	if got := status(); got != "resolved" {
		t.Fatalf("after a counter reset the alert is %q, want resolved", got)
	}
	sample(5, 2)
	if got := status(); got != "firing" {
		t.Fatalf("after a kill following the reset the alert is %q, want firing", got)
	}
}

// Only a counter rises from sample to sample; on a share or a per-second rate
// the condition would be a typo for ">".
func TestIncreasedIsOnlyForCumulativeReadings(t *testing.T) {
	rule := func(metric string) domain.AlertRule {
		return domain.AlertRule{Name: "r", Metric: metric, Operator: domain.OperatorIncreased, Threshold: 0, Duration: "0s", Severity: "warning"}
	}
	for _, metric := range []string{"oom_kills", "throttled_usec", "throttled_count"} {
		if err := validateAlertRule(rule(metric)); err != nil {
			t.Errorf("increased on %s was refused: %v", metric, err)
		}
	}
	for _, metric := range []string{"cpu", "nic_errors_eno1", "nic_crc_eno1", "log_err"} {
		if err := validateAlertRule(rule(metric)); err == nil {
			t.Errorf("increased on %s was accepted", metric)
		}
	}
}
