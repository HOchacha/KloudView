package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// reportVMs posts an inventory listing these guests as name=state/reason.
func (f *serviceFixture) reportVMs(guests ...string) {
	f.t.Helper()
	rows := []string{}
	for _, guest := range guests {
		name, state, _ := strings.Cut(guest, "=")
		state, reason, _ := strings.Cut(state, "/")
		rows = append(rows, `{"name":"`+name+`","state":"`+state+`","stateReason":"`+reason+`"}`)
	}
	if got := f.call(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/inventory", `{"hostname":"node-01","vms":[`+strings.Join(rows, ",")+`]}`); got.Code != http.StatusOK {
		f.t.Fatalf("inventory = %d %s", got.Code, got.Body.String())
	}
}

func (f *serviceFixture) allVMAlerts() []domain.Alert {
	f.t.Helper()
	alerts := []domain.Alert{}
	for _, alert := range f.memory.ListAlerts() {
		if alert.RuleID != "" {
			alerts = append(alerts, alert)
		}
	}
	return alerts
}

// A guest the host stopped alerts; one its owner or an operator stopped does
// not, though both read "shut off" or "paused".
func TestAVMStateRuleAlertsOnHostStopsOnly(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(`{"name":"Guest stopped by host","kind":"vm-state","duration":"0s","severity":"critical","enabled":true}`)

	f.reportVMs(
		"owner-off=shut off/shutdown", "forced-off=shut off/destroyed", "held=paused/user", "rebooted-host=shut off/unknown",
		"qemu-died=shut off/crashed", "nfs-hung=paused/ioerror", "panicked=crashed/panicked", "up=running/booted",
	)
	got := map[string]string{}
	for _, alert := range f.allVMAlerts() {
		got[alert.Summary] = alert.Status
	}
	want := map[string]string{
		"qemu-died is shut off (crashed)": "firing",
		"nfs-hung is paused (ioerror)":    "firing",
		"panicked is crashed (panicked)":  "firing",
	}
	if len(got) != len(want) {
		t.Fatalf("alerts = %v, want only the host's stops %v", got, want)
	}
	for summary, status := range want {
		if got[summary] != status {
			t.Errorf("%q = %q, want %q", summary, got[summary], status)
		}
	}

	// The storage comes back and the guest resumes; the crashed one is
	// undefined. Both resolve; the one still crashed keeps firing.
	f.reportVMs("nfs-hung=running/unpaused", "panicked=crashed/panicked")
	got = map[string]string{}
	for _, alert := range f.allVMAlerts() {
		got[alert.Summary] = alert.Status
	}
	for summary, status := range map[string]string{
		"qemu-died is shut off (crashed)": "resolved",
		"nfs-hung is paused (ioerror)":    "resolved",
		"panicked is crashed (panicked)":  "firing",
	} {
		if got[summary] != status {
			t.Errorf("after recovery %q = %q, want %q", summary, got[summary], status)
		}
	}
}

// The ten-minute case: a host stop alerts once it has lasted the duration.
func TestAVMStateRuleWaitsOutItsDuration(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(`{"name":"Guest stopped by host","kind":"vm-state","duration":"10m","severity":"critical","enabled":true}`)
	seen := time.Now().UTC()
	f.reportVMs("nfs-hung=paused/ioerror")

	heartbeat := func(at time.Time) {
		agent, _ := f.memory.Agent(f.agent.Agent.ID)
		agent.LastSeenAt = at
		f.memory.UpsertAgent(agent)
		f.server.evaluateVMStateRules(agent.ID, at)
	}
	heartbeat(seen.Add(9 * time.Minute))
	if got := f.allVMAlerts(); len(got) != 0 {
		t.Fatalf("paused 9 of 10 minutes: %+v", got)
	}
	heartbeat(seen.Add(10*time.Minute + time.Second))
	if got := f.allVMAlerts(); len(got) != 1 || got[0].Status != "firing" {
		t.Fatalf("paused past 10 minutes: %+v, want one firing alert", got)
	}
}

// The grade on the resource list follows the reason too: crashed was graded
// healthy before, because only "dead" was critical.
func TestAGuestIsGradedOnItsStateAndReason(t *testing.T) {
	f := newServiceFixture(t)
	f.reportVMs("owner-off=shut off/shutdown", "qemu-died=shut off/crashed", "panicked=crashed/panicked", "nfs-hung=paused/ioerror", "held=paused/user", "busy=blocked/unknown", "up=running/booted", "asleep=suspended/unknown")
	want := map[string]domain.Health{
		"owner-off": domain.HealthWarning, "qemu-died": domain.HealthCritical, "panicked": domain.HealthCritical,
		"nfs-hung": domain.HealthCritical, "held": domain.HealthWarning, "busy": domain.HealthHealthy,
		"up": domain.HealthHealthy, "asleep": domain.HealthWarning,
	}
	for name, health := range want {
		resource, ok := f.memory.Resource(stableID(string(domain.ResourceVM), f.agent.Agent.NodeID+"-"+name))
		if !ok || resource.Health != health {
			t.Errorf("%s = %q, want %q", name, resource.Health, health)
		}
	}
}

func TestAVMStateRuleTakesNoCondition(t *testing.T) {
	f := newServiceFixture(t)
	if got := f.call(http.MethodPost, "/api/v1/alert-rules", `{"name":"x","kind":"vm-state","metric":"cpu","operator":">","threshold":1,"duration":"0s","severity":"critical","enabled":true}`); got.Code != http.StatusBadRequest {
		t.Fatalf("vm-state rule with a metric = %d, want 400", got.Code)
	}
}

// The metric path carries the state every tick, so the grade moves with it
// instead of waiting for the next inventory.
func TestAVMReadingRegradesTheGuest(t *testing.T) {
	memory, handler, credential := vmFixture(t)
	body := `{"nodeId":"node-node-01","items":[{"name":"web-01","state":"shut off","stateReason":"crashed"}]}`
	if recorder := postVMMetrics(t, handler, credential, body); recorder.Code != http.StatusAccepted {
		t.Fatalf("ingest = %d %s", recorder.Code, recorder.Body.String())
	}
	resource, _ := memory.Resource(stableID(string(domain.ResourceVM), "node-node-01-web-01"))
	if resource.Health != domain.HealthCritical || resource.Attributes["stateReason"] != "crashed" {
		t.Fatalf("after a crash reading: health %q, reason %q", resource.Health, resource.Attributes["stateReason"])
	}
}

// An inventory with an empty guest list is libvirt failing to answer, not
// every guest undefined at once: alerts on guests still known keep firing
// instead of resolving and firing again at the next full list.
func TestAnEmptyGuestListResolvesNothing(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(`{"name":"Guest stopped by host","kind":"vm-state","duration":"0s","severity":"critical","enabled":true}`)
	f.reportVMs("qemu-died=shut off/crashed", "up=running/booted")

	f.reportVMs()
	alerts := f.allVMAlerts()
	if len(alerts) != 1 || alerts[0].Status != "firing" {
		t.Fatalf("after an empty list: %+v, want the crash still firing", alerts)
	}
	f.reportVMs("qemu-died=shut off/crashed", "up=running/booted")
	if got := f.allVMAlerts(); len(got) != 1 || got[0].Status != "firing" || got[0].ID != alerts[0].ID {
		t.Fatalf("after the full list again: %+v, want the same alert still firing", got)
	}
}

// Maintenance mode is a silence on the guest, and the guest reads
// "maintenance" for as long as it runs: neither a crash reading on the metric
// path nor the next inventory regrades it out of maintenance.
func TestAGuestInMaintenanceStaysInMaintenanceThroughEveryReading(t *testing.T) {
	f := newServiceFixture(t)
	f.reportVMs("web-01=running/booted")
	id := stableID(string(domain.ResourceVM), f.agent.Agent.NodeID+"-web-01")
	start, end := window()
	if got := f.call(http.MethodPost, "/api/v1/alert-silences", `{"name":"Patch web-01","resourceIds":["`+id+`"],"startsAt":"`+start+`","endsAt":"`+end+`"}`); got.Code != http.StatusCreated {
		t.Fatalf("maintenance = %d %s", got.Code, got.Body.String())
	}
	health := func() domain.Health {
		t.Helper()
		var resource domain.Resource
		if err := json.Unmarshal(f.call(http.MethodGet, "/api/v1/resources/"+id, "").Body.Bytes(), &resource); err != nil {
			t.Fatal(err)
		}
		return resource.Health
	}

	if got := f.call(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/vm-metrics", `{"nodeId":"`+f.agent.Agent.NodeID+`","items":[{"name":"web-01","state":"shut off","stateReason":"crashed"}]}`); got.Code != http.StatusAccepted {
		t.Fatalf("vm-metrics = %d %s", got.Code, got.Body.String())
	}
	if got := health(); got != domain.HealthMaintenance {
		t.Fatalf("after a crash reading: %q, want maintenance", got)
	}
	f.reportVMs("web-01=shut off/crashed")
	if got := health(); got != domain.HealthMaintenance {
		t.Fatalf("after the next inventory: %q, want maintenance", got)
	}
}
