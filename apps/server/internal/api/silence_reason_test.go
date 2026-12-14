package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A silence keeps why it was opened and which notice announced the work.
func TestASilenceRecordsItsReasonAndNotice(t *testing.T) {
	f := newServiceFixture(t)
	now := time.Now().UTC()
	body := `{"name":"Rack 8 firmware","reason":"BMC 펌웨어 업데이트","noticeId":"NOTICE-2026-031","startsAt":"` + now.Format(time.RFC3339) + `","endsAt":"` + now.Add(time.Hour).Format(time.RFC3339) + `"}`
	if got := f.call(http.MethodPost, "/api/v1/alert-silences", body); got.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", got.Code, got.Body.String())
	}
	var listed struct{ Items []domain.AlertSilence }
	json.Unmarshal(f.call(http.MethodGet, "/api/v1/alert-silences", "").Body.Bytes(), &listed)
	if len(listed.Items) != 1 || listed.Items[0].Reason != "BMC 펌웨어 업데이트" || listed.Items[0].NoticeID != "NOTICE-2026-031" {
		t.Fatalf("listed = %+v", listed.Items)
	}

	long := `{"name":"x","reason":"` + strings.Repeat("a", silenceReasonLimit+1) + `","startsAt":"` + now.Format(time.RFC3339) + `","endsAt":"` + now.Add(time.Hour).Format(time.RFC3339) + `"}`
	if got := f.call(http.MethodPost, "/api/v1/alert-silences", long); got.Code != http.StatusBadRequest {
		t.Fatalf("an over-long reason = %d, want 400", got.Code)
	}
}

// The alerts of a silence are those open at some moment of its window, on a
// resource it covers.
func TestASilenceListsTheAlertsOpenInItsWindow(t *testing.T) {
	f := newServiceFixture(t)
	now := time.Now().UTC()
	node := f.agent.Agent.NodeID
	f.memory.UpsertResource(domain.Resource{ID: "node-other", Name: "other", Type: domain.ResourceNode})
	at := func(offset time.Duration) *time.Time { moment := now.Add(offset); return &moment }
	for _, alert := range []domain.Alert{
		{ID: "before", Name: "before", Status: "resolved", ResourceID: node, StartedAt: now.Add(-3 * time.Hour), ResolvedAt: at(-2 * time.Hour)},
		{ID: "held", Name: "held", Status: "silenced", ResourceID: node, StartedAt: now.Add(-2 * time.Hour)},
		{ID: "inside", Name: "inside", Status: "resolved", ResourceID: node, StartedAt: now.Add(-30 * time.Minute), ResolvedAt: at(-10 * time.Minute)},
		{ID: "elsewhere", Name: "elsewhere", Status: "firing", ResourceID: "node-other", StartedAt: now.Add(-30 * time.Minute)},
	} {
		f.memory.PutAlert(alert)
	}
	body := `{"name":"Rack 8","reason":"firmware","resourceIds":["` + node + `"],"startsAt":"` + now.Add(-time.Hour).Format(time.RFC3339) + `","endsAt":"` + now.Add(time.Hour).Format(time.RFC3339) + `"}`
	created := f.call(http.MethodPost, "/api/v1/alert-silences", body)
	var silence domain.AlertSilence
	if err := json.Unmarshal(created.Body.Bytes(), &silence); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", created.Code, created.Body.String())
	}

	got := f.call(http.MethodGet, "/api/v1/alert-silences/"+silence.ID+"/alerts", "")
	var listed struct{ Items []domain.Alert }
	json.Unmarshal(got.Body.Bytes(), &listed)
	names := []string{}
	for _, alert := range listed.Items {
		names = append(names, alert.Name)
	}
	if strings.Join(names, ",") != "held,inside" {
		t.Fatalf("alerts under the silence = %v (%d %s), want held,inside oldest first", names, got.Code, got.Body.String())
	}
	if missing := f.call(http.MethodGet, "/api/v1/alert-silences/no-such/alerts", ""); missing.Code != http.StatusNotFound {
		t.Fatalf("unknown silence = %d, want 404", missing.Code)
	}
}
