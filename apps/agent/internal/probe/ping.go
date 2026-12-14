// Package probe holds what the server asks this agent to collect for its
// rules beyond its own readings, and measures the ICMP reachability of the
// targets it names: packet loss and round-trip time per target, as metric
// readings.
package probe

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrNotPermitted is an echo the kernel refused to send for this process:
// unprivileged ICMP sockets are limited to the groups in
// net.ipv4.ping_group_range. A round that meets it yields no reading, since
// the target was never asked.
var ErrNotPermitted = errors.New("icmp not permitted: the agent's group is outside net.ipv4.ping_group_range")

// Pinger sends one echo request to addr and waits for its reply until ctx
// ends. Any error other than ErrNotPermitted counts as a lost echo.
type Pinger interface {
	Echo(ctx context.Context, addr netip.Addr, seq uint16) (time.Duration, error)
}

// Round is how one probe of one target is shaped: Count echoes, Spacing
// apart, each waiting at most Timeout. A round lasts at most
// (Count-1)*Spacing + Timeout, however dead the target.
type Round struct {
	Count   int
	Spacing time.Duration
	Timeout time.Duration
}

var DefaultRound = Round{Count: 5, Spacing: 200 * time.Millisecond, Timeout: time.Second}

// Result is what one round saw. RTTs holds one entry per reply received.
type Result struct {
	Sent int
	RTTs []time.Duration
}

// Run sends the round's echoes to addr and collects the replies. It returns
// ErrNotPermitted, and no result, when the kernel refuses ICMP to this process.
func (r Round) Run(ctx context.Context, pinger Pinger, addr netip.Addr) (Result, error) {
	var (
		mu        sync.Mutex
		result    = Result{Sent: r.Count}
		forbidden bool
		wg        sync.WaitGroup
	)
	ctx, cancel := context.WithTimeout(ctx, time.Duration(r.Count-1)*r.Spacing+r.Timeout)
	defer cancel()
	for i := range r.Count {
		if i > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(r.Spacing):
			}
		}
		wg.Add(1)
		go func(seq uint16) {
			defer wg.Done()
			echoCtx, done := context.WithTimeout(ctx, r.Timeout)
			defer done()
			rtt, err := pinger.Echo(echoCtx, addr, seq)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case errors.Is(err, ErrNotPermitted):
				forbidden = true
			case err == nil:
				result.RTTs = append(result.RTTs, rtt)
			}
		}(uint16(i + 1))
	}
	wg.Wait()
	if forbidden {
		return Result{}, ErrNotPermitted
	}
	return result, nil
}

// Readings names a round's outcome for target name: ping_loss_<name> in
// percent and ping_rtt_<name>, the mean reply time in milliseconds. A round
// with no reply has no RTT reading: 100% loss is the reading that says so.
func (res Result) Readings(name string) map[string]float64 {
	if res.Sent == 0 {
		return nil
	}
	out := map[string]float64{"ping_loss_" + name: 100 * float64(res.Sent-len(res.RTTs)) / float64(res.Sent)}
	if len(res.RTTs) > 0 {
		var total time.Duration
		for _, rtt := range res.RTTs {
			total += rtt
		}
		out["ping_rtt_"+name] = float64(total.Microseconds()) / float64(len(res.RTTs)) / 1000
	}
	return out
}

// targetName is a label short enough that ping_loss_<name> stays within the
// agent's 48-character reading names. "gw" is the default gateway.
var targetName = regexp.MustCompile(`^[a-z][a-z0-9]{0,15}$`)

// ValidTargetName reports whether name can label a target's readings.
func ValidTargetName(name string) bool { return targetName.MatchString(name) }

// DefaultGateway reads /proc/net/route and returns the IPv4 gateway of the
// up default route with the lowest metric.
func DefaultGateway(routes io.Reader) (netip.Addr, bool) {
	const rtfUp, rtfGateway = 0x1, 0x2
	var (
		best   netip.Addr
		metric = -1
	)
	scanner := bufio.NewScanner(routes)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 8 || fields[1] != "00000000" || fields[7] != "00000000" {
			continue
		}
		flags, err1 := strconv.ParseUint(fields[3], 16, 16)
		gateway, err2 := strconv.ParseUint(fields[2], 16, 32)
		cost, err3 := strconv.Atoi(fields[6])
		if err1 != nil || err2 != nil || err3 != nil || flags&(rtfUp|rtfGateway) != rtfUp|rtfGateway || gateway == 0 {
			continue
		}
		if metric == -1 || cost < metric {
			var ip [4]byte
			binary.LittleEndian.PutUint32(ip[:], uint32(gateway))
			best, metric = netip.AddrFrom4(ip), cost
		}
	}
	return best, metric != -1
}
