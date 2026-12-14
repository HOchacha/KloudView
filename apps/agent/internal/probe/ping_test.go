package probe

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A route table with a link route, a down default route, and two up default
// routes where the second has the lower metric.
const routeFixture = `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
ens3	0000000A	00000000	0001	0	0	0	00FFFFFF	0	0	0
ens4	00000000	0102A8C0	0002	0	0	10	00000000	0	0	0
ens3	00000000	0100000A	0003	0	0	100	00000000	0	0	0
ens5	00000000	FE01A8C0	0003	0	0	20	00000000	0	0	0
`

func TestDefaultGatewayPicksTheUpRouteWithTheLowestMetric(t *testing.T) {
	got, ok := DefaultGateway(strings.NewReader(routeFixture))
	if !ok || got != netip.MustParseAddr("192.168.1.254") {
		t.Fatalf("gateway = %v, %v; want 192.168.1.254", got, ok)
	}
}

func TestDefaultGatewayAbsentWithoutAnUpDefaultRoute(t *testing.T) {
	table := strings.Join(strings.Split(routeFixture, "\n")[:3], "\n")
	if got, ok := DefaultGateway(strings.NewReader(table)); ok {
		t.Fatalf("gateway = %v; want none", got)
	}
}

func TestTargetNamesKeepReadingNamesWithinTheCatalogRules(t *testing.T) {
	for _, name := range []string{"gw", "core1", "upstream", "abcdefghijklmnop"} {
		if !ValidTargetName(name) {
			t.Errorf("%q refused", name)
		}
	}
	for _, name := range []string{"", "1gw", "core-1", "Core", "gw_1", "abcdefghijklmnopq", "10.0.0.1"} {
		if ValidTargetName(name) {
			t.Errorf("%q accepted", name)
		}
	}
}

type fakePinger struct {
	replies map[uint16]time.Duration // seq -> rtt; absent seqs never answer
	err     error
}

func (f fakePinger) Echo(ctx context.Context, _ netip.Addr, seq uint16) (time.Duration, error) {
	if f.err != nil {
		return 0, f.err
	}
	if rtt, ok := f.replies[seq]; ok {
		return rtt, nil
	}
	<-ctx.Done()
	return 0, ctx.Err()
}

var fastRound = Round{Count: 5, Spacing: time.Millisecond, Timeout: 20 * time.Millisecond}
var gateway = netip.MustParseAddr("10.0.0.1")

func TestLossAndMeanRTTOfARound(t *testing.T) {
	pinger := fakePinger{replies: map[uint16]time.Duration{1: 2 * time.Millisecond, 2: 4 * time.Millisecond, 4: 6 * time.Millisecond}}
	result, err := fastRound.Run(context.Background(), pinger, gateway)
	if err != nil {
		t.Fatal(err)
	}
	got := result.Readings("gw")
	if got["ping_loss_gw"] != 40 || got["ping_rtt_gw"] != 4 || len(got) != 2 {
		t.Fatalf("readings = %v; want loss 40, rtt 4", got)
	}
}

func TestADeadTargetIsFullLossWithoutRTTWithinTheRoundBound(t *testing.T) {
	round := Round{Count: 5, Spacing: 20 * time.Millisecond, Timeout: 100 * time.Millisecond}
	started := time.Now()
	result, err := round.Run(context.Background(), fakePinger{}, gateway)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	if bound := 4*round.Spacing + round.Timeout + 50*time.Millisecond; elapsed > bound {
		t.Fatalf("round took %v; bound %v", elapsed, bound)
	}
	got := result.Readings("core1")
	if got["ping_loss_core1"] != 100 || len(got) != 1 {
		t.Fatalf("readings = %v; want only loss 100", got)
	}
}

func TestARefusedSocketGivesNoReading(t *testing.T) {
	result, err := fastRound.Run(context.Background(), fakePinger{err: ErrNotPermitted}, gateway)
	if !errors.Is(err, ErrNotPermitted) {
		t.Fatalf("err = %v; want ErrNotPermitted", err)
	}
	if got := result.Readings("gw"); len(got) != 0 {
		t.Fatalf("readings = %v; want none", got)
	}
}

// TestDatagramPingerOnThisHost pings loopback for real. Whether the kernel
// lets this process do so is the host's net.ipv4.ping_group_range, so the
// test asserts whichever outcome that setting promises.
func TestDatagramPingerOnThisHost(t *testing.T) {
	raw, err := os.ReadFile("/proc/sys/net/ipv4/ping_group_range")
	if err != nil {
		t.Skip("no ping_group_range:", err)
	}
	bounds := strings.Fields(string(raw))
	low, _ := strconv.Atoi(bounds[0])
	high, _ := strconv.Atoi(bounds[1])
	gid := os.Getegid()
	permitted := low <= gid && gid <= high
	for _, group := range must(os.Getgroups()) {
		permitted = permitted || low <= group && group <= high
	}
	result, err := DefaultRound.Run(context.Background(), DatagramPinger{}, netip.MustParseAddr("127.0.0.1"))
	if !permitted {
		if !errors.Is(err, ErrNotPermitted) {
			t.Fatalf("range %s excludes gid %d, yet err = %v", strings.TrimSpace(string(raw)), gid, err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Readings("lo"); got["ping_loss_lo"] != 0 || got["ping_rtt_lo"] <= 0 {
		t.Fatalf("loopback readings = %v", got)
	}
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}
