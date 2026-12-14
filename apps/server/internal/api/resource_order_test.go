package api

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

func sortedFleet(t *testing.T) http.Handler {
	t.Helper()
	memory := store.NewMemory()
	base := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	updated := map[string]time.Time{}
	for index, r := range []domain.Resource{
		{ID: "n-charlie", Name: "charlie", Type: domain.ResourceNode, AgentID: "agent-b"},
		{ID: "n-alpha", Name: "alpha", Type: domain.ResourceNode, AgentID: "agent-c"},
		{ID: "v-bravo", Name: "Bravo", Type: domain.ResourceVM, Health: domain.HealthCritical},
		{ID: "v-delta", Name: "delta", Type: domain.ResourceVM, AgentID: "agent-a"},
		{ID: "v-echo", Name: "echo", Type: domain.ResourceVM, Health: domain.HealthHealthy},
	} {
		memory.UpsertResource(r)
		updated[r.ID] = base.Add(time.Duration(index) * time.Minute)
	}
	return New(withUpdatedAt(t, memory, updated), "test-token", "").Handler()
}

// withUpdatedAt gives each resource the time it names. UpsertResource stamps
// the clock, and upserts can share one tick, so the times are written into a
// state document and read back.
func withUpdatedAt(t *testing.T, memory *store.Memory, updated map[string]time.Time) *store.Memory {
	t.Helper()
	document, err := memory.MarshalState(false)
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(document, &state); err != nil {
		t.Fatal(err)
	}
	var resources map[string]map[string]any
	if err := json.Unmarshal(state["resources"], &resources); err != nil {
		t.Fatal(err)
	}
	for id, resource := range resources {
		resource["updatedAt"] = updated[id]
	}
	if state["resources"], err = json.Marshal(resources); err != nil {
		t.Fatal(err)
	}
	if document, err = json.Marshal(state); err != nil {
		t.Fatal(err)
	}
	if memory, err = store.RestoreState(document); err != nil {
		t.Fatal(err)
	}
	for id, at := range updated {
		if got, _ := memory.Resource(id); !got.UpdatedAt.Equal(at) {
			t.Fatalf("%s updated at %v, want %v", id, got.UpdatedAt, at)
		}
	}
	return memory
}

// Two updates a nanosecond apart still sort apart.
func TestResourceListSortsUpdatesANanosecondApart(t *testing.T) {
	memory := store.NewMemory()
	at := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	updated := map[string]time.Time{}
	for index, name := range []string{"later", "earlier"} {
		memory.UpsertResource(domain.Resource{ID: "n-" + name, Name: name, Type: domain.ResourceNode})
		updated["n-"+name] = at.Add(time.Duration(1-index) * time.Nanosecond)
	}
	handler := New(withUpdatedAt(t, memory, updated), "test-token", "").Handler()
	for query, want := range map[string]string{"sort=updated": "earlier,later", "sort=updated&order=desc": "later,earlier"} {
		if code, page := getResources(t, handler, query); code != http.StatusOK || pageNames(page) != want {
			t.Errorf("?%s = %d %s, want %s", query, code, pageNames(page), want)
		}
	}
}

type resourcePage struct {
	Items      []domain.Resource `json:"items"`
	NextOffset int               `json:"nextOffset"`
	NextCursor string            `json:"nextCursor"`
}

func getResources(t *testing.T, handler http.Handler, query string) (int, resourcePage) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/resources?"+query, nil)
	authorize(request)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	var page resourcePage
	_ = json.Unmarshal(recorder.Body.Bytes(), &page)
	return recorder.Code, page
}

func pageNames(page resourcePage) string {
	names := []string{}
	for _, item := range page.Items {
		names = append(names, item.Name)
	}
	return strings.Join(names, ",")
}

// The whole filtered list is sorted before it is cut into pages, so the first
// page of a sort is the top of the fleet, not the top of one store page.
func TestResourceListSortsTheWholeListBeforePaging(t *testing.T) {
	handler := sortedFleet(t)
	for query, want := range map[string]string{
		"":                                "alpha,charlie,Bravo,delta,echo",
		"sort=name":                       "alpha,Bravo,charlie,delta,echo",
		"sort=name&order=desc":            "echo,delta,charlie,Bravo,alpha",
		"sort=updated&order=desc":         "echo,delta,Bravo,alpha,charlie",
		"sort=agent&limit=3":              "delta,charlie,alpha",
		"sort=agent&order=desc":           "alpha,charlie,delta,Bravo,echo",
		"sort=type&order=desc":            "Bravo,delta,echo,alpha,charlie",
		"sort=name&order=desc&limit=2":    "echo,delta",
		"sort=name&limit=2&offset=2":      "charlie,delta",
		"sort=updated&order=asc&offset=3": "delta,echo",
	} {
		code, page := getResources(t, handler, query)
		if code != http.StatusOK || pageNames(page) != want {
			t.Errorf("?%s = %d %s, want %s", query, code, pageNames(page), want)
		}
	}
}

// A resource with no agent has no value to compare, so it is last whichever
// way the column is sorted, and ties keep the default order.
func TestResourceListSortsMissingValuesLastAndTiesStable(t *testing.T) {
	handler := sortedFleet(t)
	// alpha, charlie and delta have agents that never reported: unknown health,
	// which is no reading, so they trail in the default order both ways.
	for query, want := range map[string]string{
		"sort=health":            "echo,Bravo,alpha,charlie,delta",
		"sort=health&order=desc": "Bravo,echo,alpha,charlie,delta",
		"sort=agent":             "delta,charlie,alpha,Bravo,echo",
	} {
		if _, page := getResources(t, handler, query); pageNames(page) != want {
			t.Errorf("?%s = %s, want %s", query, pageNames(page), want)
		}
	}
}

func TestResourceListRejectsUnknownSortAndCursorWithSort(t *testing.T) {
	handler := sortedFleet(t)
	for _, query := range []string{"sort=owner", "sort=name&order=up", "order=desc", "sort=name&cursor=abc"} {
		if code, _ := getResources(t, handler, query); code != http.StatusBadRequest {
			t.Errorf("?%s = %d, want 400", query, code)
		}
	}
	_, page := getResources(t, handler, "sort=name&limit=2")
	if page.NextCursor != "" || page.NextOffset != 2 {
		t.Errorf("a sorted page offers cursor %q and offset %d; want offset only", page.NextCursor, page.NextOffset)
	}
}

func TestNaturalCompareReadsNumbersAsNumbers(t *testing.T) {
	ordered := []string{"", "host", "host-2", "host-02a", "host-10", "host-10b", "hosta", "r1n9", "r1n10", "r2n1"}
	for i := range ordered {
		for j := range ordered {
			got := naturalCompare(ordered[i], ordered[j])
			want := cmp.Compare(i, j)
			if got != want {
				t.Errorf("naturalCompare(%q, %q) = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}
}
