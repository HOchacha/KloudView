package probe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kloudview/kloudview/apps/agent/internal/inventory"
)

// Runner probes the applied config's targets on its own goroutine, one
// target after another, so a dead target never delays the sample loop.
// The loop only reads the latest results.
type Runner struct {
	pinger Pinger
	round  Round
	// routes and groupRange are /proc/net/route and
	// /proc/sys/net/ipv4/ping_group_range, for the gateway and the reason
	// ICMP is denied.
	routes, groupRange string
	configs            chan *PingConfig

	mu          sync.Mutex
	readings    map[string]float64
	status      inventory.PingStatus
	unavailable []inventory.UnavailableReading
	changed     bool
}

func NewRunner() *Runner {
	return newRunner(DatagramPinger{}, DefaultRound, "/proc/net/route", "/proc/sys/net/ipv4/ping_group_range")
}

func newRunner(pinger Pinger, round Round, routes, groupRange string) *Runner {
	return &Runner{pinger: pinger, round: round, routes: routes, groupRange: groupRange, configs: make(chan *PingConfig, 1), status: inventory.PingStatus{State: "idle"}}
}

// Set hands the runner a new ping config, probed at once. A config not yet
// picked up is replaced.
func (r *Runner) Set(config *PingConfig) {
	select {
	case <-r.configs:
	default:
	}
	r.configs <- config
}

// Run probes every IntervalSeconds until ctx ends. With no targets it is
// idle and sends nothing.
func (r *Runner) Run(ctx context.Context) {
	var config *PingConfig
	var next <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case config = <-r.configs:
		case <-next:
		}
		r.probe(ctx, config)
		next = nil
		if config != nil && len(config.Targets) > 0 {
			next = time.After(time.Duration(config.IntervalSeconds) * time.Second)
		}
	}
}

// probe runs one round over every target and publishes what it saw. A
// target the kernel will not let the agent ping stops the round: the
// refusal holds for every target, and no reading is made up for any.
func (r *Runner) probe(ctx context.Context, config *PingConfig) {
	readings := map[string]float64{}
	unavailable := []inventory.UnavailableReading{}
	status := inventory.PingStatus{State: "idle"}
	if config != nil && len(config.Targets) > 0 {
		status.State = "ok"
	}
	for _, target := range targetsOf(config) {
		addr, ok := targetAddress(target.Address)
		if target.Gateway {
			addr, ok = r.gateway()
		}
		if !ok {
			for _, prefix := range []string{"ping_loss_", "ping_rtt_"} {
				unavailable = append(unavailable, inventory.UnavailableReading{Reading: prefix + target.Name, Reason: "no default route"})
			}
			continue
		}
		result, err := r.round.Run(ctx, r.pinger, addr)
		if errors.Is(err, ErrNotPermitted) {
			readings, unavailable = nil, nil
			status = inventory.PingStatus{State: "denied", Reason: r.deniedReason()}
			break
		}
		maps.Copy(readings, result.Readings(target.Name))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if status != r.status || !slices.Equal(unavailable, r.unavailable) {
		r.changed = true
		if status != r.status {
			slog.Info("ping state changed", "state", status.State, "reason", status.Reason)
		}
	}
	r.readings, r.status, r.unavailable = readings, status, unavailable
}

func targetsOf(config *PingConfig) []Target {
	if config == nil {
		return nil
	}
	return config.Targets
}

func (r *Runner) gateway() (addr netip.Addr, ok bool) {
	file, err := os.Open(r.routes)
	if err != nil {
		return addr, false
	}
	defer file.Close()
	return DefaultGateway(file)
}

// deniedReason names the setting that refused ICMP and the agent's group,
// which is what the operator changes.
func (r *Runner) deniedReason() string {
	raw, err := os.ReadFile(r.groupRange)
	if err != nil {
		return fmt.Sprintf("the kernel refused an ICMP socket to agent gid %d", os.Getgid())
	}
	return fmt.Sprintf("net.ipv4.ping_group_range is %q; agent gid %d is outside it", strings.Join(strings.Fields(string(raw)), " "), os.Getgid())
}

// Readings is the latest round's readings, for the sample loop to add.
func (r *Runner) Readings() map[string]float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.readings)
}

// Report fills the inventory's probes section with the probing state.
func (r *Runner) Report(probes *inventory.Probes) {
	r.mu.Lock()
	defer r.mu.Unlock()
	status := r.status
	probes.Ping = &status
	probes.Unavailable = slices.Clone(r.unavailable)
}

// Changed says whether the state or the unavailable readings changed since
// the last call, so the inventory goes out now.
func (r *Runner) Changed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	changed := r.changed
	r.changed = false
	return changed
}
