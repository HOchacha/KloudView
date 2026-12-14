package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// serviceFixture is one enrolled node and the console that watches it.
type serviceFixture struct {
	t       *testing.T
	memory  *store.Memory
	server  *Server
	handler http.Handler
	agent   enrollResponse
}

func newServiceFixture(t *testing.T) *serviceFixture {
	t.Helper()
	memory := store.NewMemory()
	server := New(memory, "test-token", "")
	handler := server.Handler()
	return &serviceFixture{t: t, memory: memory, server: server, handler: handler, agent: enrolAgent(t, handler)}
}

func (f *serviceFixture) call(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if strings.HasPrefix(path, "/api/v1/agents/"+f.agent.Agent.ID+"/") {
		request.Header.Set("Authorization", "Bearer "+f.agent.Credential)
	} else {
		authorize(request)
	}
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

func (f *serviceFixture) rule(body string) {
	f.t.Helper()
	if got := f.call(http.MethodPost, "/api/v1/alert-rules", body); got.Code != http.StatusCreated {
		f.t.Fatalf("rule = %d %s", got.Code, got.Body.String())
	}
}

// report posts an inventory listing these units as unit=active/sub.
func (f *serviceFixture) report(units ...string) {
	f.t.Helper()
	rows := []string{}
	for _, unit := range units {
		name, state, _ := strings.Cut(unit, "=")
		active, sub, _ := strings.Cut(state, "/")
		rows = append(rows, `{"name":"`+name+`","load":"loaded","active":"`+active+`","sub":"`+sub+`"}`)
	}
	f.inventory(`"services":[` + strings.Join(rows, ",") + `]`)
}

// inventory posts an inventory carrying these JSON fields beside the hostname.
func (f *serviceFixture) inventory(fields string) {
	f.t.Helper()
	if fields != "" {
		fields = "," + fields
	}
	if got := f.call(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/inventory", `{"hostname":"node-01"`+fields+`}`); got.Code != http.StatusOK {
		f.t.Fatalf("inventory = %d %s", got.Code, got.Body.String())
	}
}

// heartbeatAt is the agent checking in at a chosen time, which is when a
// running duration is looked at again.
func (f *serviceFixture) heartbeatAt(at time.Time) {
	agent, _ := f.memory.Agent(f.agent.Agent.ID)
	agent.LastSeenAt = at
	f.memory.UpsertAgent(agent)
	f.server.evaluateWatchRules(agent.ID, at)
}

// alerts maps each unit with an alert to that alert's status and summary.
func (f *serviceFixture) alerts() map[string]domain.Alert {
	f.t.Helper()
	var body struct{ Items []domain.Alert }
	if err := json.Unmarshal(f.call(http.MethodGet, "/api/v1/alerts", "").Body.Bytes(), &body); err != nil {
		f.t.Fatal(err)
	}
	byUnit := map[string]domain.Alert{}
	for _, alert := range body.Items {
		byUnit[alert.Unit] = alert
	}
	return byUnit
}

func TestAServiceRuleFiresPerUnitAndResolvesWhenActive(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(`{"name":"Control plane","kind":"service","units":["cloudstack-management","mysql.service","nginx","libvirtd","openvpn@server"],"duration":"0s","severity":"critical","enabled":true}`)

	f.report("cloudstack-management.service=active/running", "mysql.service=active/running", "nginx.service=reloading/reload", "libvirtd.service=active/running", "openvpn@server.service=active/running")
	if got := f.alerts(); len(got) != 0 {
		t.Fatalf("every unit is up, yet alerts were raised: %+v", got)
	}

	// failed, a crash loop between restarts, stopped, and uninstalled are all down.
	f.report("cloudstack-management.service=failed/failed", "mysql.service=activating/auto-restart", "nginx.service=inactive/dead", "openvpn@server.service=active/running")
	got := f.alerts()
	want := map[string]string{
		"cloudstack-management.service": "cloudstack-management.service is failed",
		"mysql.service":                 "mysql.service is inactive (activating/auto-restart)",
		"nginx.service":                 "nginx.service is inactive (dead)",
		"libvirtd.service":              "libvirtd.service is absent",
	}
	if len(got) != len(want) {
		t.Fatalf("alerts = %+v, want one for each of %v", got, want)
	}
	for unit, summary := range want {
		alert := got[unit]
		if alert.Status != "firing" || alert.Summary != summary || alert.Severity != "critical" || alert.ResourceID != f.agent.Agent.NodeID {
			t.Errorf("%s: %+v, want firing critical %q on the node", unit, alert, summary)
		}
	}

	f.report("cloudstack-management.service=active/running", "mysql.service=failed/failed", "nginx.service=active/running", "libvirtd.service=active/running", "openvpn@server.service=active/running")
	for unit, status := range map[string]string{"cloudstack-management.service": "resolved", "mysql.service": "firing", "nginx.service": "resolved", "libvirtd.service": "resolved"} {
		if got := f.alerts()[unit].Status; got != status {
			t.Errorf("%s back up: %q, want %q", unit, got, status)
		}
	}
}

// Inventory arrives every five minutes and heartbeats every ten seconds; the
// duration is measured from when the unit was first seen down, and a
// heartbeat is what notices it has run out.
func TestAServiceRuleWaitsOutItsDuration(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(`{"name":"Management","kind":"service","units":["cloudstack-management"],"duration":"5m","severity":"critical","enabled":true}`)
	seen := time.Now().UTC()
	f.report("cloudstack-management.service=failed/failed")

	f.heartbeatAt(seen.Add(4 * time.Minute))
	if got := f.alerts(); len(got) != 0 {
		t.Fatalf("down 4 of 5 minutes: %+v", got)
	}
	f.heartbeatAt(seen.Add(5*time.Minute + time.Second))
	if got := f.alerts()["cloudstack-management.service"]; got.Status != "firing" || got.StartedAt.Before(seen) || got.StartedAt.After(seen.Add(time.Second)) {
		t.Fatalf("down past 5 minutes: %+v, want firing since %v", got, seen)
	}
}

func TestAServiceRuleStaysQuietWhenItCannotKnow(t *testing.T) {
	rule := `{"name":"Database","kind":"service","units":["mysql"],"duration":"0s","severity":"warning","enabled":true}`

	t.Run("agent offline", func(t *testing.T) {
		f := newServiceFixture(t)
		f.rule(rule)
		agent, _ := f.memory.Agent(f.agent.Agent.ID)
		agent.LastSeenAt = time.Now().UTC().Add(-time.Minute)
		f.memory.UpsertAgent(agent)
		f.report("mysql.service=failed/failed")
		if got := f.alerts(); len(got) != 0 {
			t.Fatalf("an offline node raised %+v", got)
		}
	})
	t.Run("no service list", func(t *testing.T) {
		f := newServiceFixture(t)
		f.rule(rule)
		f.report()
		if got := f.alerts(); len(got) != 0 {
			t.Fatalf("an inventory without services raised %+v", got)
		}
	})
	t.Run("silenced", func(t *testing.T) {
		f := newServiceFixture(t)
		f.rule(rule)
		now := time.Now().UTC()
		silence := `{"name":"DB upgrade","resourceIds":["` + f.agent.Agent.NodeID + `"],"startsAt":"` + now.Add(-time.Minute).Format(time.RFC3339) + `","endsAt":"` + now.Add(time.Hour).Format(time.RFC3339) + `"}`
		if got := f.call(http.MethodPost, "/api/v1/alert-silences", silence); got.Code != http.StatusCreated {
			t.Fatalf("silence = %d %s", got.Code, got.Body.String())
		}
		f.report("mysql.service=failed/failed")
		if got := f.alerts(); len(got) != 0 {
			t.Fatalf("a silenced node raised %+v", got)
		}
	})
}

func TestAServiceRuleWatchesOnlyNodesItsSelectorMatches(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(`{"name":"Database","kind":"service","units":["mysql"],"duration":"0s","severity":"warning","selector":{"role":"db"},"enabled":true}`)
	f.report("mysql.service=failed/failed")
	if got := f.alerts(); len(got) != 0 {
		t.Fatalf("a node without role=db raised %+v", got)
	}

	node, _ := f.memory.Resource(f.agent.Agent.NodeID)
	node.Tags = map[string]string{"role": "db"}
	f.memory.UpsertResource(node)
	f.report("mysql.service=failed/failed")
	if got := f.alerts()["mysql.service"]; got.Status != "firing" {
		t.Fatalf("a role=db node: %+v", got)
	}
}

// Rules saved before kinds existed carry no kind. They must still load,
// validate and fire on their reading.
func TestARuleWithoutAKindIsAMetricRule(t *testing.T) {
	var stored domain.AlertRule
	if err := json.Unmarshal([]byte(`{"id":"alert-rule-1","name":"CPU","metric":"cpu","operator":">","threshold":90,"duration":"0s","severity":"warning","enabled":true}`), &stored); err != nil {
		t.Fatal(err)
	}
	if err := validateAlertRule(stored); err != nil {
		t.Fatalf("a stored metric rule no longer validates: %v", err)
	}
	f := newServiceFixture(t)
	f.memory.PutAlertRule(stored)
	f.report("mysql.service=failed/failed")
	if got := f.alerts(); len(got) != 0 {
		t.Fatalf("a metric rule reacted to services: %+v", got)
	}
	if got := f.call(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/metrics", `{"resourceId":"`+f.agent.Agent.NodeID+`","cpu":95}`); got.Code != http.StatusAccepted {
		t.Fatalf("metric = %d %s", got.Code, got.Body.String())
	}
	if got := f.alerts()[""]; got.Status != "firing" || got.RuleID != stored.ID {
		t.Fatalf("cpu at 95: %+v", got)
	}
}

func TestAServiceRuleNamesServiceUnitsOnly(t *testing.T) {
	rule := func(units ...string) domain.AlertRule {
		return domain.AlertRule{Name: "r", Kind: domain.RuleKindService, Units: units, Duration: "1m", Severity: "warning"}
	}
	for _, units := range [][]string{{"nginx"}, {"nginx.service"}, {"openvpn@server"}, {"php8.1-fpm"}, {"systemd-fsck@dev-disk-by\\x2duuid.service"}} {
		if err := validateAlertRule(rule(units...)); err != nil {
			t.Errorf("%v was refused: %v", units, err)
		}
	}
	for _, units := range [][]string{nil, {""}, {"nginx", "nginx.service"}, {"logrotate.timer"}, {"docker.socket"}, {"my service"}, {"a/b"}} {
		if err := validateAlertRule(rule(units...)); err == nil {
			t.Errorf("%v was accepted", units)
		}
	}
	mixed := rule("nginx")
	mixed.Metric, mixed.Operator = "cpu", ">"
	if validateAlertRule(mixed) == nil {
		t.Error("a service rule with a metric condition was accepted")
	}
	metricWithUnits := domain.AlertRule{Name: "r", Metric: "cpu", Operator: ">", Threshold: 1, Units: []string{"nginx"}, Duration: "1m", Severity: "warning"}
	if validateAlertRule(metricWithUnits) == nil {
		t.Error("a metric rule with units was accepted")
	}
	if validateAlertRule(domain.AlertRule{Name: "r", Kind: "file", Duration: "1m", Severity: "warning"}) == nil {
		t.Error("an unknown kind was accepted")
	}
}

// The form offers the units the caller's nodes actually run.
func TestTheRuleFormIsToldWhichUnitsNodesRun(t *testing.T) {
	f := newServiceFixture(t)
	f.report("nginx.service=active/running", "cloudstack-management.service=failed/failed")
	var body struct{ ReportedServices []string }
	if err := json.Unmarshal(f.call(http.MethodGet, "/api/v1/alert-rules", "").Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if strings.Join(body.ReportedServices, ",") != "cloudstack-management,nginx" {
		t.Fatalf("reportedServices = %v", body.ReportedServices)
	}
}
