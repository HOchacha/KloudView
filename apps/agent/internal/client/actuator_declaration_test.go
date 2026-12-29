package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/agent/internal/actuator"
)

// What the server is posted when the helper answered: the declared names and
// verbs exactly as the actuator redacted them down to, with the node and when
// the agent read them, on a route of its own. The agent adds nothing to the
// answer and takes nothing out of it, so there is no second place a field could
// drift from the actuator's.
func TestTheDeclarationReportCarriesTheAnswerAndWhenItWasRead(t *testing.T) {
	observedAt := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	var path string
	var body struct {
		NodeID      string `json:"nodeId"`
		Declaration struct {
			State      string    `json:"state"`
			Digest     string    `json:"digest"`
			ObservedAt time.Time `json:"observedAt"`
			Services   []struct {
				Unit       string   `json:"unit"`
				Verbs      []string `json:"verbs"`
				Hold       string   `json:"hold"`
				CannotHold bool     `json:"cannotHold"`
				Remedy     string   `json:"remedy"`
			} `json:"services"`
			Clusters  []string `json:"clusters"`
			Addresses []string `json:"addresses"`
		} `json:"declaration"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	client := New(server.URL, "test-token", "0.1.0", false, false, Trust{})
	declared := actuator.Summary{
		State: actuator.DeclarationRead, Digest: "9b1d4e2f7a0c8351",
		Services: []actuator.SummaryService{
			{Unit: "ledger-db.service", Verbs: []string{"restart", "fence"}, Hold: "mask"},
			{Unit: "api.service", Verbs: []string{"fence"}, CannotHold: true,
				Reason: "systemd does not know this unit", Remedy: "install the unit on this host"},
		},
		Clusters:  []string{"pg-main"},
		Addresses: []string{"pg-vip"},
	}
	if err := client.ActuatorDeclaration("agent-01", "node-01", declared, observedAt); err != nil {
		t.Fatalf("report: %v", err)
	}

	if path != "/api/v1/agents/agent-01/actuator-declaration" {
		t.Errorf("path = %q", path)
	}
	if body.NodeID != "node-01" {
		t.Errorf("nodeId = %q", body.NodeID)
	}
	posted := body.Declaration
	if posted.State != actuator.DeclarationRead || posted.Digest != "9b1d4e2f7a0c8351" {
		t.Errorf("declaration = %+v", posted)
	}
	if !posted.ObservedAt.Equal(observedAt) {
		t.Errorf("observedAt = %v, want %v", posted.ObservedAt, observedAt)
	}
	if len(posted.Services) != 2 {
		t.Fatalf("services = %+v", posted.Services)
	}
	if posted.Services[0].Hold != "mask" {
		t.Errorf("the hold did not survive the report: %+v", posted.Services[0])
	}
	// A unit that cannot be held travels with both halves of what an operator
	// has to know: a cannotHold with no remedy is a problem nobody can act on.
	if !posted.Services[1].CannotHold || posted.Services[1].Remedy == "" {
		t.Errorf("a unit that cannot be held travelled without its remedy: %+v", posted.Services[1])
	}
	if len(posted.Clusters) != 1 || posted.Clusters[0] != "pg-main" {
		t.Errorf("clusters = %v", posted.Clusters)
	}
	if len(posted.Addresses) != 1 || posted.Addresses[0] != "pg-vip" {
		t.Errorf("addresses = %v", posted.Addresses)
	}
}
