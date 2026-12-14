package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// A restart serves as soon as each resource's newest sample is back, and reads
// the rest of the day while it serves. In between, counters carry on from the
// stored sample, rules compare with it, the unranged series is the whole day,
// and what arrives is kept when the day lands.
func TestARestartServesBeforeTheDayIsReadBack(t *testing.T) {
	databaseURL := os.Getenv("KLOUDVIEW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("KLOUDVIEW_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	database, err := store.OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.Exec(ctx, `TRUNCATE kloudview_documents, metric_samples, metric_rollup, resources, agent_inventories`)
	conn.Close(ctx)
	if err != nil {
		t.Fatal(err)
	}

	const runtimeID = "d4a3340c5323"
	const rxRate = 104857600
	before := store.NewMemory()
	handler := New(before, "test-token", "").Handler()
	enrolled := enrolAgent(t, handler)
	agentID, nodeID, credential := enrolled.Agent.ID, enrolled.Agent.NodeID, enrolled.Credential
	inventory := `{"hostname":"node-01","containers":[{"id":"` + runtimeID + `","name":"web","image":"nginx","state":"running","runtime":"docker"}]}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+agentID+"/inventory", strings.NewReader(inventory))
	request.Header.Set("Authorization", "Bearer "+credential)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("inventory = %d %s", recorder.Code, recorder.Body.String())
	}
	vmID := stableID(string(domain.ResourceVM), nodeID+"-web-01")
	before.UpsertResource(domain.Resource{ID: vmID, Name: "web-01", Type: domain.ResourceVM, AgentID: agentID, Attributes: map[string]string{"name": "web-01"}})
	send := func(handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		if strings.HasPrefix(path, "/api/v1/agents/"+agentID+"/") {
			request.Header.Set("Authorization", "Bearer "+credential)
		} else {
			authorize(request)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	start := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	ingest := func(handler http.Handler, minute, kills int) {
		t.Helper()
		at := start.Add(time.Duration(minute) * time.Minute).Format(time.RFC3339)
		vm := `{"nodeId":"` + nodeID + `","timestamp":"` + at + `","items":[{"name":"web-01","state":"running","networkRxRate":` + strconv.Itoa(rxRate) + `,"networkTxRate":0}]}`
		if got := send(handler, http.MethodPost, "/api/v1/agents/"+agentID+"/vm-metrics", vm); got.Code != http.StatusAccepted {
			t.Fatalf("vm sample = %d %s", got.Code, got.Body.String())
		}
		container := `{"nodeId":"` + nodeID + `","timestamp":"` + at + `","items":[{"id":"` + runtimeID + `","cpuPercent":1,"memoryPercent":1,"oomKills":` + strconv.Itoa(kills) + `}]}`
		if got := send(handler, http.MethodPost, "/api/v1/agents/"+agentID+"/container-metrics", container); got.Code != http.StatusAccepted {
			t.Fatalf("container sample = %d %s", got.Code, got.Body.String())
		}
	}
	if got := send(handler, http.MethodPost, "/api/v1/alert-rules", `{"name":"OOM","metric":"oom_kills","operator":"increased","threshold":0,"duration":"0s","severity":"critical","enabled":true}`); got.Code != http.StatusCreated {
		t.Fatalf("rule = %d %s", got.Code, got.Body.String())
	}
	for minute := range 3 {
		ingest(handler, minute, 2)
	}
	if err := database.Save(ctx, before, nil); err != nil {
		t.Fatal(err)
	}

	// The restart, stopped where the server starts serving.
	after, _, err := database.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !after.RecentMetricsLoading() {
		t.Fatal("the store does not say the day is still loading")
	}
	server := New(after, "test-token", "").WithRecentMetrics(database.RecentMetrics)
	handler = server.Handler()
	if got := send(handler, http.MethodGet, "/healthz", ""); got.Code != http.StatusOK {
		t.Fatalf("healthz while loading = %d", got.Code)
	}
	ingest(handler, 3, 3)
	if rate := after.NetworkRate(vmID); rate.Rx != rxRate {
		t.Fatalf("vm rate after the restart = %v, want the %d sent: the counter began again from 0", rate.Rx, rxRate)
	}
	var alerts struct{ Items []domain.Alert }
	if err := json.Unmarshal(send(handler, http.MethodGet, "/api/v1/alerts", "").Body.Bytes(), &alerts); err != nil {
		t.Fatal(err)
	}
	if len(alerts.Items) != 1 || alerts.Items[0].Status != "firing" {
		t.Fatalf("alerts after a kill just after the restart = %+v, want the increased rule firing", alerts.Items)
	}
	series := func() (items []domain.MetricSample, loading bool) {
		t.Helper()
		var body struct {
			Items   []domain.MetricSample
			Loading bool
		}
		if err := json.Unmarshal(send(handler, http.MethodGet, "/api/v1/resources/"+vmID+"/metrics", "").Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Items, body.Loading
	}
	if items, loading := series(); len(items) != 4 || loading {
		t.Fatalf("vm series while loading = %d samples (loading %v), want the 3 stored and the 1 since", len(items), loading)
	}

	// Two database reads at once while loading; a third answers from memory
	// at once instead of queueing behind them.
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	blocked := New(after, "test-token", "").WithRecentMetrics(func(ctx context.Context, id string) ([]domain.MetricSample, error) {
		started <- struct{}{}
		<-release
		return database.RecentMetrics(ctx, id)
	}).Handler()
	done := make(chan struct{}, 2)
	for range 2 {
		go func() {
			send(blocked, http.MethodGet, "/api/v1/resources/"+vmID+"/metrics", "")
			done <- struct{}{}
		}()
	}
	<-started
	<-started
	var crowded struct {
		Items   []domain.MetricSample
		Loading bool
	}
	third := make(chan []byte, 1)
	go func() { third <- send(blocked, http.MethodGet, "/api/v1/resources/"+vmID+"/metrics", "").Body.Bytes() }()
	select {
	case body := <-third:
		if err := json.Unmarshal(body, &crowded); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("a third read queued behind two running database reads instead of answering from memory")
	}
	if !crowded.Loading {
		t.Fatal("a third read while two database reads run did not answer from memory with loading: true")
	}
	close(release)
	<-done
	<-done
	flag := func(path string) bool {
		t.Helper()
		var body struct{ Loading bool }
		if err := json.Unmarshal(send(handler, http.MethodGet, path, "").Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Loading
	}
	if !flag("/api/v1/metrics/timeseries") || !flag("/api/v1/utilization") {
		t.Fatal("the fleet series and utilization do not say the day is still loading")
	}
	var utilization struct{ Nodes []utilizationNode }
	if err := json.Unmarshal(send(handler, http.MethodGet, "/api/v1/utilization", "").Body.Bytes(), &utilization); err != nil {
		t.Fatal(err)
	}
	if len(utilization.Nodes) != 1 || utilization.Nodes[0].Recommendation != "pending" {
		t.Fatalf("utilization nodes while loading = %+v, want the node's rightsizing pending, not judged on minutes", utilization.Nodes)
	}

	if _, err := database.LoadRecentMetrics(ctx, after); err != nil {
		t.Fatal(err)
	}
	if after.RecentMetricsLoading() || flag("/api/v1/metrics/timeseries") || flag("/api/v1/utilization") {
		t.Fatal("still loading after the day was read back")
	}
	items, _ := series()
	if len(items) != 4 || !items[3].Timestamp.Equal(start.Add(3*time.Minute)) {
		t.Fatalf("vm series after the load = %+v, want the 3 stored and the one that arrived during the load", items)
	}
}
