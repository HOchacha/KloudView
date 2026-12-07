package api

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// vmFixture enrols an agent and gives it a node with one VM on it, the way an
// inventory report would.
func vmFixture(t *testing.T) (*store.Memory, http.Handler, string) {
	t.Helper()
	memory := store.NewMemory()
	handler := New(memory, "test-token", "").Handler()
	enroll := httptest.NewRequest(http.MethodPost, "/api/v1/agents/enroll", strings.NewReader(`{"token":"test-token","hostname":"node-01"}`))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, enroll)
	var enrolled struct {
		Agent      domain.Agent `json:"agent"`
		Credential string       `json:"credential"`
	}
	json.Unmarshal(recorder.Body.Bytes(), &enrolled)
	memory.UpsertResource(domain.Resource{
		ID:   stableID(string(domain.ResourceVM), enrolled.Agent.NodeID+"-web-01"),
		Name: "web-01", Type: domain.ResourceVM, AgentID: enrolled.Agent.ID,
		Attributes: map[string]string{"name": "web-01"},
	})
	return memory, handler, enrolled.Credential
}

func postVMMetrics(t *testing.T, handler http.Handler, credential, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/agent-node-01/vm-metrics", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+credential)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestVMMetricsBecomeSamplesTheConsoleCanChart(t *testing.T) {
	memory, handler, credential := vmFixture(t)
	body := `{"nodeId":"node-node-01","items":[{"name":"web-01","state":"running","vcpus":2,"cpuPercent":37.5,"memoryBytes":101711872,"memoryLimitBytes":268435456,"memoryPercent":37.9,"hostMemoryBytes":551931904,"diskReadBytes":1500,"diskWriteBytes":2750,"networkRxRate":2048,"networkTxRate":1024}]}`
	if recorder := postVMMetrics(t, handler, credential, body); recorder.Code != http.StatusAccepted {
		t.Fatalf("ingest = %d %s", recorder.Code, recorder.Body.String())
	}
	resourceID := stableID(string(domain.ResourceVM), "node-node-01-web-01")
	samples := memory.Metrics(resourceID)
	if len(samples) != 1 {
		t.Fatalf("samples = %d, want the reading to be chartable", len(samples))
	}
	sample := samples[0]
	if sample.CPU != 37.5 || sample.Memory != 37.9 {
		t.Fatalf("sample = %+v", sample)
	}
	// The first reading starts the counter; the rate shows from the second.
	if sample.NetworkRx != 0 || sample.NetworkTx != 0 {
		t.Fatalf("network = %d/%d, want counters starting at 0", sample.NetworkRx, sample.NetworkTx)
	}
	// Absolute figures stay on the resource, where the console reads them next
	// to the state. The guest's use and the emulator's cost are separate.
	resource, _ := memory.Resource(resourceID)
	for key, want := range map[string]string{
		"memoryUsedBytes": "101711872",
		"memoryBytes":     "268435456",
		"hostMemoryBytes": "551931904",
		"vcpus":           "2",
		"state":           "running",
	} {
		if resource.Attributes[key] != want {
			t.Errorf("attribute %s = %q, want %q", key, resource.Attributes[key], want)
		}
	}
}

func TestVMMetricsForAnUnknownDomainAreDropped(t *testing.T) {
	memory, handler, credential := vmFixture(t)
	body := `{"nodeId":"node-node-01","items":[{"name":"not-reported-yet","cpuPercent":10}]}`
	recorder := postVMMetrics(t, handler, credential, body)
	if recorder.Code != http.StatusAccepted || !strings.Contains(recorder.Body.String(), `"accepted":0`) {
		t.Fatalf("ingest = %d %s", recorder.Code, recorder.Body.String())
	}
	// It must not invent a resource: the inventory owns what exists.
	if _, found := memory.Resource(stableID(string(domain.ResourceVM), "node-node-01-not-reported-yet")); found {
		t.Fatal("a metric reading created a resource the inventory never reported")
	}
}

func TestVMMetricsRejectAnotherAgentsNode(t *testing.T) {
	_, handler, credential := vmFixture(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/agent-somebody-else/vm-metrics",
		strings.NewReader(`{"nodeId":"node-node-01","items":[{"name":"web-01","cpuPercent":10}]}`))
	request.Header.Set("Authorization", "Bearer "+credential)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code == http.StatusAccepted {
		t.Fatalf("an agent posted readings for a node it does not own: %d", recorder.Code)
	}
}

// libvirt reports a rate; every other resource's network is a cumulative
// counter the rate is read back from. Stored as the counter, a steady 100 MB/s
// read as no traffic at all, because the rate did not change.
func TestVMNetworkRatesReadBackAsTheRateSent(t *testing.T) {
	memory, handler, credential := vmFixture(t)
	resourceID := stableID(string(domain.ResourceVM), "node-node-01-web-01")
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	for step := range 3 {
		at := start.Add(time.Duration(step) * 10 * time.Second).Format(time.RFC3339)
		body := `{"nodeId":"node-node-01","timestamp":"` + at + `","items":[{"name":"web-01","state":"running","networkRxRate":104857600,"networkTxRate":2048}]}`
		if recorder := postVMMetrics(t, handler, credential, body); recorder.Code != http.StatusAccepted {
			t.Fatalf("ingest = %d %s", recorder.Code, recorder.Body.String())
		}
	}
	rate := memory.NetworkRate(resourceID)
	if rate.Rx != 104857600 || rate.Tx != 2048 {
		t.Fatalf("rate = %+v, want the steady 100 MB/s and 2 KB/s that were sent", rate)
	}
}

// A reading no NIC could produce is held at the ceiling, so it neither wraps
// the counter nor puts the guest at the top of every ranking.
func TestAnImpossibleVMRateIsHeldAtTheCeiling(t *testing.T) {
	memory, handler, credential := vmFixture(t)
	resourceID := stableID(string(domain.ResourceVM), "node-node-01-web-01")
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	var last uint64
	for step, rate := range []string{"1000", "1e20", "1e20", "-5"} {
		at := start.Add(time.Duration(step) * 10 * time.Second).Format(time.RFC3339)
		body := `{"nodeId":"node-node-01","timestamp":"` + at + `","items":[{"name":"web-01","state":"running","networkRxRate":` + rate + `,"networkTxRate":` + rate + `}]}`
		if recorder := postVMMetrics(t, handler, credential, body); recorder.Code != http.StatusAccepted {
			t.Fatalf("ingest = %d %s", recorder.Code, recorder.Body.String())
		}
		sample, _ := memory.LatestMetric(resourceID)
		if sample.NetworkRx < last {
			t.Fatalf("step %d: counter went from %d to %d", step, last, sample.NetworkRx)
		}
		last = sample.NetworkRx
		if step == 2 {
			if rate := memory.NetworkRate(resourceID); rate.Rx > maxVMNetworkRate {
				t.Fatalf("rate = %v, want at most the ceiling %v", rate.Rx, maxVMNetworkRate)
			}
		}
	}
	if rate := memory.NetworkRate(resourceID); rate.Rx != 0 {
		t.Fatalf("a negative rate read as %v, want 0", rate.Rx)
	}
}

func TestAdvanceCounterSaturates(t *testing.T) {
	if got := advanceCounter(math.MaxUint64-10, 1e12, 1000); got != math.MaxUint64 {
		t.Fatalf("near the top = %d, want it to saturate", got)
	}
	if got := advanceCounter(100, math.NaN(), 10); got != 100 {
		t.Fatalf("NaN = %d, want the counter unchanged", got)
	}
	if got := advanceCounter(100, 5, 10); got != 150 {
		t.Fatalf("ordinary = %d, want 150", got)
	}
}
