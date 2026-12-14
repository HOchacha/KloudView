package probe

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/agent/internal/inventory"
)

func testRunner(t *testing.T, pinger Pinger, routes string) *Runner {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "route"), []byte(routes), 0o600)
	os.WriteFile(filepath.Join(dir, "range"), []byte("1\t0\n"), 0o600)
	return newRunner(pinger, Round{Count: 2, Spacing: time.Millisecond, Timeout: 20 * time.Millisecond}, filepath.Join(dir, "route"), filepath.Join(dir, "range"))
}

func report(r *Runner) inventory.Probes {
	var probes inventory.Probes
	r.Report(&probes)
	return probes
}

// A refused socket gives no reading at all, never a made-up 100% loss, and
// the state says which setting refused it.
func TestADeniedRoundReportsDeniedAndNoReadings(t *testing.T) {
	r := testRunner(t, fakePinger{err: ErrNotPermitted}, routeFixture)
	r.probe(context.Background(), &PingConfig{IntervalSeconds: 60, Targets: []Target{{Name: "core1", Address: "10.0.0.1"}, {Name: "gw", Gateway: true}}})
	if got := r.Readings(); len(got) != 0 {
		t.Fatalf("readings = %v, want none", got)
	}
	got := report(r).Ping
	if got.State != "denied" || !strings.Contains(got.Reason, `net.ipv4.ping_group_range is "1 0"`) {
		t.Fatalf("ping = %+v", got)
	}
	if !r.Changed() || r.Changed() {
		t.Fatal("the change to denied was not reported exactly once")
	}
}

// Targets that answer give loss and RTT; one that answers nothing reads
// 100% loss; a gateway with no default route is unavailable, not lost.
func TestARoundReadsEachTargetAndMarksTheMissingGateway(t *testing.T) {
	noRoute := strings.Join(strings.Split(routeFixture, "\n")[:3], "\n")
	r := testRunner(t, fakePinger{replies: map[uint16]time.Duration{1: 2 * time.Millisecond, 2: 4 * time.Millisecond}}, noRoute)
	r.probe(context.Background(), &PingConfig{IntervalSeconds: 60, Targets: []Target{{Name: "core1", Address: "10.0.0.1"}, {Name: "gw", Gateway: true}}})
	if got, want := r.Readings(), map[string]float64{"ping_loss_core1": 0, "ping_rtt_core1": 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("readings = %v, want %v", got, want)
	}
	probes := report(r)
	if probes.Ping.State != "ok" || len(probes.Unavailable) != 2 || probes.Unavailable[0] != (inventory.UnavailableReading{Reading: "ping_loss_gw", Reason: "no default route"}) {
		t.Fatalf("probes = %+v", probes)
	}

	dead := testRunner(t, fakePinger{}, routeFixture)
	dead.probe(context.Background(), &PingConfig{IntervalSeconds: 60, Targets: []Target{{Name: "gw", Gateway: true}}})
	if got := dead.Readings(); !reflect.DeepEqual(got, map[string]float64{"ping_loss_gw": 100}) {
		t.Fatalf("readings of a silent gateway = %v", got)
	}
}

// With no targets the runner is idle and reads nothing.
func TestARunnerWithoutTargetsIsIdle(t *testing.T) {
	r := testRunner(t, fakePinger{err: ErrNotPermitted}, routeFixture)
	r.probe(context.Background(), &PingConfig{IntervalSeconds: 60, Targets: []Target{}})
	if got := report(r).Ping; got.State != "idle" || len(r.Readings()) != 0 {
		t.Fatalf("ping = %+v, readings %v", got, r.Readings())
	}
}
