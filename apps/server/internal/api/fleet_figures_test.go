package api

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// The dashboard's live figures, its utilization chart, the capacity card and
// the utilization page each read a different endpoint. They are one figure:
// the online hosts' share of cores and memory in use, and their mean disk.
// Guests and processes run on those hosts and are already in their numbers;
// a host whose agent went quiet is not under any load now.
// addFinished records a reading in a minute and an hour that have both ended,
// since the fleet series draws only whole buckets: the minute chart reads the
// one, the hourly utilization trend the other. The latest sample is the
// reading too, so the live figures see the same.
func addFinished(memory *store.Memory, now time.Time, sample domain.MetricSample) {
	for _, at := range []time.Time{now.Truncate(time.Hour).Add(-30 * time.Second), now.Truncate(time.Minute).Add(-30 * time.Second)} {
		sample.Timestamp = at
		memory.AddMetric(sample)
	}
}

func TestFleetFiguresAgreeAcrossEndpoints(t *testing.T) {
	memory := store.NewMemory()
	now := time.Now().UTC()
	host := func(id string, kind domain.ResourceType, cores, memoryBytes float64, seen time.Time) {
		agentID := "agent-" + id
		memory.UpsertResource(domain.Resource{ID: id, Name: id, Type: kind, AgentID: agentID, Health: domain.HealthHealthy})
		memory.UpsertAgent(domain.Agent{ID: agentID, NodeID: id, LastSeenAt: seen})
		memory.PutInventory(domain.AgentInventory{AgentID: agentID, NodeID: id, Data: map[string]any{"cpuCount": cores, "memoryBytes": memoryBytes}, ObservedAt: seen})
	}
	host("hv-big", domain.ResourceHypervisor, 32, 64e9, now)
	host("node-small", domain.ResourceNode, 4, 8e9, now)
	host("node-gone", domain.ResourceNode, 64, 64e9, now.Add(-2*time.Hour))
	addFinished(memory, now, domain.MetricSample{ResourceID: "hv-big", CPU: 50, Memory: 40, Disk: 30})
	addFinished(memory, now, domain.MetricSample{ResourceID: "node-small", CPU: 10, Memory: 80, Disk: 70})
	memory.AddMetric(domain.MetricSample{ResourceID: "node-gone", CPU: 99, Memory: 99, Disk: 99, Timestamp: now.Add(-2 * time.Hour)})
	memory.UpsertResource(domain.Resource{ID: "vm-1", Name: "vm-1", Type: domain.ResourceVM, AgentID: "agent-hv-big", Health: domain.HealthHealthy})
	addFinished(memory, now, domain.MetricSample{ResourceID: "vm-1", CPU: 100, Memory: 100, Disk: 100})
	for i := range 50 {
		id := fmt.Sprintf("proc-%d", i)
		memory.UpsertResource(domain.Resource{ID: id, Name: id, Type: domain.ResourceProcess, AgentID: "agent-node-small", Health: domain.HealthHealthy})
		memory.AddMetric(domain.MetricSample{ResourceID: id, CPU: 0.1, Memory: 0.1, Timestamp: now})
	}
	handler := New(memory, "test-token", "").Handler()
	get := func(path string, into any) {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		authorize(request)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", path, recorder.Code, recorder.Body.String())
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), into); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	// 32 cores at 50% and 4 at 10%: 16.4 of 36 cores. 64 GB at 40% and 8 GB
	// at 80%: 32 of 72 GB. Disk is the mean of 30 and 70.
	const wantCPU, wantMemory, wantDisk = 16.4 / 36 * 100, 32.0 / 72 * 100, 50.0
	near := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}

	var summary domain.MetricSummary
	get("/api/v1/metrics/summary", &summary)
	near("summary cpu", summary.CPUAvg, wantCPU)
	near("summary memory", summary.MemoryAvg, wantMemory)
	near("summary disk", summary.DiskAvg, wantDisk)
	if summary.Count != 2 {
		t.Errorf("summary count = %d, want the 2 online hosts", summary.Count)
	}
	// The busiest host, not the guest at 100% or the quiet host at 99%.
	near("summary cpu max", summary.CPUMax, 50)

	var series struct{ Items []domain.MetricPoint }
	get("/api/v1/metrics/timeseries?minutes=60&bucketSeconds=60", &series)
	if len(series.Items) == 0 {
		t.Fatal("timeseries is empty")
	}
	latest := series.Items[len(series.Items)-1]
	near("timeseries cpu", latest.CPU, wantCPU)
	near("timeseries memory", latest.Memory, wantMemory)
	near("timeseries disk", latest.Disk, wantDisk)

	var utilization struct {
		Fleet struct {
			CPU    float64 `json:"cpu"`
			Memory float64 `json:"memory"`
			Disk   float64 `json:"disk"`
			Cores  float64 `json:"coresTotal"`
		} `json:"fleet"`
		Nodes []struct {
			ID    string `json:"id"`
			Stale bool   `json:"metricsStale"`
		} `json:"nodes"`
	}
	get("/api/v1/utilization", &utilization)
	// The quiet host is still listed, and says why it is not in the figures.
	stale := map[string]bool{}
	for _, node := range utilization.Nodes {
		stale[node.ID] = node.Stale
	}
	if len(stale) != 3 || !stale["node-gone"] || stale["hv-big"] || stale["node-small"] {
		t.Errorf("utilization nodes stale = %v, want only node-gone of 3", stale)
	}
	near("utilization cpu", utilization.Fleet.CPU, wantCPU)
	near("utilization memory", utilization.Fleet.Memory, wantMemory)
	near("utilization disk", utilization.Fleet.Disk, wantDisk)
	near("utilization cores", utilization.Fleet.Cores, 36)

	var overview struct {
		Total   int                         `json:"total"`
		Types   map[domain.ResourceType]int `json:"types"`
		Metrics domain.MetricSummary        `json:"metrics"`
	}
	get("/api/v1/overview", &overview)
	near("overview cpu", overview.Metrics.CPUAvg, wantCPU)
	// Every kind is counted, processes included, and the kinds add up to the
	// total the banner shows.
	want := map[domain.ResourceType]int{domain.ResourceHypervisor: 1, domain.ResourceNode: 2, domain.ResourceVM: 1, domain.ResourceProcess: 50}
	sum := 0
	for kind, count := range want {
		if overview.Types[kind] != count {
			t.Errorf("overview types[%s] = %d, want %d", kind, overview.Types[kind], count)
		}
		sum += count
	}
	if overview.Total != sum {
		t.Errorf("overview total = %d, want %d", overview.Total, sum)
	}

	// One resource asked for by id is its own figure, whatever its kind.
	var guest domain.MetricSummary
	get("/api/v1/metrics/summary?resourceId=vm-1", &guest)
	near("vm cpu", guest.CPUAvg, 100)
}

// A host with no inventory yet has no capacity to weigh by. On its own its
// figure is its own usage, not zero.
func TestFleetFiguresWithoutInventoryAreThePlainMean(t *testing.T) {
	memory := store.NewMemory()
	now := time.Now().UTC()
	for id, cpu := range map[string]float64{"node-a": 20, "node-b": 40} {
		memory.UpsertResource(domain.Resource{ID: id, Name: id, Type: domain.ResourceNode, AgentID: "agent-" + id, Health: domain.HealthHealthy})
		memory.UpsertAgent(domain.Agent{ID: "agent-" + id, NodeID: id, LastSeenAt: now})
		memory.AddMetric(domain.MetricSample{ResourceID: id, CPU: cpu, Memory: cpu, Disk: cpu, Timestamp: now})
	}
	handler := New(memory, "test-token", "").Handler()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/metrics/summary", nil)
	authorize(request)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	var summary domain.MetricSummary
	if err := json.Unmarshal(recorder.Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.CPUAvg != 30 || summary.MemoryAvg != 30 {
		t.Fatalf("cpu %v memory %v, want the plain mean 30", summary.CPUAvg, summary.MemoryAvg)
	}
}

// A restart reloads a day of samples, among them those of processes the
// store has since pruned, so the store holds samples of resources it does not
// know. Production read Live disk 0.0% for "13867 hosts", its chart 8.8% and
// Trends 1.3%: every surface counted those samples as hosts with an empty
// disk. Disk is the mean of the online hosts that reported, on every surface,
// and the count is of those hosts.
func TestFleetDiskIsTheSameOnEverySurface(t *testing.T) {
	memory := store.NewMemory()
	now := time.Now().UTC()
	host := func(id string, kind domain.ResourceType) {
		agentID := "agent-" + id
		memory.UpsertResource(domain.Resource{ID: id, Name: id, Type: kind, AgentID: agentID, Health: domain.HealthHealthy})
		memory.UpsertAgent(domain.Agent{ID: agentID, NodeID: id, LastSeenAt: now})
		memory.PutInventory(domain.AgentInventory{AgentID: agentID, NodeID: id, Data: map[string]any{"cpuCount": 8.0, "memoryBytes": 16e9}, ObservedAt: now})
	}
	host("hv-1", domain.ResourceHypervisor)
	host("node-1", domain.ResourceNode)
	// Enrolled and online, but no sample yet: it has no disk figure to give.
	host("node-new", domain.ResourceNode)
	addFinished(memory, now, domain.MetricSample{ResourceID: "hv-1", CPU: 20, Memory: 20, Disk: 30})
	addFinished(memory, now, domain.MetricSample{ResourceID: "node-1", CPU: 20, Memory: 20, Disk: 70})
	memory.UpsertResource(domain.Resource{ID: "vm-1", Name: "vm-1", Type: domain.ResourceVM, AgentID: "agent-hv-1", Health: domain.HealthHealthy})
	addFinished(memory, now, domain.MetricSample{ResourceID: "vm-1", CPU: 50, Memory: 50})
	memory.UpsertResource(domain.Resource{ID: "ctr-1", Name: "ctr-1", Type: domain.ResourceContainer, AgentID: "agent-node-1", Health: domain.HealthHealthy})
	addFinished(memory, now, domain.MetricSample{ResourceID: "ctr-1", CPU: 5, Memory: 5})
	for i := range 200 {
		memory.AddMetric(domain.MetricSample{ResourceID: fmt.Sprintf("process-pruned-%d", i), CPU: 0.1, Memory: 0.1, Timestamp: now})
	}
	handler := New(memory, "test-token", "").Handler()
	get := func(path string, into any) {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		authorize(request)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", path, recorder.Code, recorder.Body.String())
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), into); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	const wantDisk = 50.0

	var summary domain.MetricSummary
	get("/api/v1/metrics/summary", &summary)
	if summary.DiskAvg != wantDisk || summary.Count != 2 {
		t.Errorf("live: disk %v over %d hosts, want %v over 2", summary.DiskAvg, summary.Count, wantDisk)
	}

	var chart struct{ Items []domain.MetricPoint }
	get("/api/v1/metrics/timeseries?minutes=60&bucketSeconds=60", &chart)
	if len(chart.Items) == 0 || chart.Items[len(chart.Items)-1].Disk != wantDisk {
		t.Errorf("host utilization chart: %+v, want its latest disk %v", chart.Items, wantDisk)
	}

	var utilization struct {
		Fleet struct {
			Disk float64 `json:"disk"`
		} `json:"fleet"`
		Series []struct {
			Disk float64 `json:"disk"`
		} `json:"series"`
	}
	get("/api/v1/utilization", &utilization)
	if utilization.Fleet.Disk != wantDisk {
		t.Errorf("utilization fleet disk = %v, want %v", utilization.Fleet.Disk, wantDisk)
	}
	if len(utilization.Series) == 0 || utilization.Series[len(utilization.Series)-1].Disk != wantDisk {
		t.Errorf("trends: %+v, want its latest disk %v", utilization.Series, wantDisk)
	}
}
