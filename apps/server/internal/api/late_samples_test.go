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
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// An agent that kept its samples through an outage sends them once the
// server answers again, after the live sample that told it so. Those samples
// are the past: they fill the charts, but rules judge the present, so one
// that breaches a rule fires nothing and one that does not leaves a firing
// alert alone.
func TestAReplayedPastSampleNeitherFiresNorResolves(t *testing.T) {
	handler := New(store.NewMemory(), "test-token", "").Handler()
	call := func(path, body string, auth func(*http.Request)) *httptest.ResponseRecorder {
		t.Helper()
		method := http.MethodPost
		if body == "" {
			method = http.MethodGet
		}
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		auth(request)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	if got := call("/api/v1/agents/enroll", `{"token":"test-token","hostname":"node-01"}`, func(*http.Request) {}); got.Code != http.StatusCreated && got.Code != http.StatusOK {
		t.Fatalf("enroll = %d %s", got.Code, got.Body.String())
	}
	if got := call("/api/v1/alert-rules", `{"name":"CPU","metric":"cpu","operator":">","threshold":90,"duration":"0s","severity":"critical","enabled":true}`, authorize); got.Code != http.StatusCreated {
		t.Fatalf("rule = %d %s", got.Code, got.Body.String())
	}
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	sample := func(minute, cpu int) {
		t.Helper()
		body := `{"resourceId":"node-node-01","timestamp":"` + start.Add(time.Duration(minute)*time.Minute).Format(time.RFC3339) + `","cpu":` + strconv.Itoa(cpu) + `}`
		if got := call("/api/v1/agents/agent-node-01/metrics", body, agentAuthorize); got.Code != http.StatusAccepted {
			t.Fatalf("sample at minute %d = %d %s", minute, got.Code, got.Body.String())
		}
	}
	alerts := func() []domain.Alert {
		t.Helper()
		var body struct{ Items []domain.Alert }
		if err := json.Unmarshal(call("/api/v1/alerts", "", authorize).Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Items
	}

	sample(0, 10)
	// The outage: minutes 1 and 2 were kept on the agent. Minute 3 is live.
	sample(3, 10)
	sample(1, 95)
	if got := alerts(); len(got) != 0 {
		t.Fatalf("a replayed breach from minute 1 raised %d alerts, want none", len(got))
	}
	sample(4, 95)
	if got := alerts(); len(got) != 1 || got[0].Status != "firing" {
		t.Fatalf("a live breach left alerts %+v, want one firing", got)
	}
	sample(2, 10)
	sample(4, 10)
	if got := alerts(); len(got) != 1 || got[0].Status != "firing" {
		t.Fatalf("a replayed calm sample, and a resend of the newest, left alerts %+v, want the one still firing", got)
	}
	sample(5, 10)
	if got := alerts(); len(got) != 1 || got[0].Status != "resolved" {
		t.Fatalf("a live calm sample left alerts %+v, want the one resolved", got)
	}
}

// A guest's rate is stored as a counter built up from the sample before. A
// replayed sample is built from the one just before it in time, not from the
// newest, so the rate read back across the outage is the rate that was sent.
func TestReplayedVMSamplesKeepTheirRate(t *testing.T) {
	memory, handler, credential := vmFixture(t)
	resourceID := stableID(string(domain.ResourceVM), "node-node-01-web-01")
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	for _, step := range []int{0, 3, 1, 2} {
		at := start.Add(time.Duration(step) * 10 * time.Second).Format(time.RFC3339)
		body := `{"nodeId":"node-node-01","timestamp":"` + at + `","items":[{"name":"web-01","state":"running","networkRxRate":1000,"networkTxRate":10}]}`
		if recorder := postVMMetrics(t, handler, credential, body); recorder.Code != http.StatusAccepted {
			t.Fatalf("ingest = %d %s", recorder.Code, recorder.Body.String())
		}
	}
	samples := memory.Metrics(resourceID)
	for index := 1; index < len(samples); index++ {
		seconds := samples[index].Timestamp.Sub(samples[index-1].Timestamp).Seconds()
		if rate := float64(samples[index].NetworkRx-samples[index-1].NetworkRx) / seconds; rate != 1000 {
			t.Fatalf("receive rate between samples %d and %d = %v, want the 1000 sent", index-1, index, rate)
		}
	}
	if rate := memory.NetworkRate(resourceID); rate.Rx != 1000 || rate.Tx != 10 {
		t.Fatalf("latest rate = %+v, want 1000 and 10", rate)
	}
}
