package actuator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeARP answers the two questions the vip actions ask of the network.
type fakeARP struct {
	mu          sync.Mutex
	answeredBy  string
	probeErr    error
	announceErr error
	announces   int
	probes      int
}

func (f *fakeARP) probe(_ string, _ netip.Addr, _ time.Duration) (bool, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probes++
	if f.probeErr != nil {
		return false, "", f.probeErr
	}
	return f.answeredBy != "", f.answeredBy, nil
}

func (f *fakeARP) announce(string, netip.Addr) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.announces++
	return f.announceErr
}

// fakeIP is enough of the ip command to hold an address list that the add and
// the remove change and the proof reads back.
type fakeIP struct {
	mu         sync.Mutex
	interfaces map[string]*fakeLink
	calls      []string
	fail       map[string]error
	// deaf names an interface where add and del exit zero and change nothing,
	// which is what a proof that reads back exists to catch.
	deaf map[string]bool
}

type fakeLink struct {
	operState string
	addresses []string // CIDR
}

func newFakeIP() *fakeIP {
	return &fakeIP{interfaces: map[string]*fakeLink{}, fail: map[string]error{}, deaf: map[string]bool{}}
}

func (f *fakeIP) run(_ context.Context, _ string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	joined := strings.Join(args, " ")
	f.calls = append(f.calls, joined)
	if err := f.fail[joined]; err != nil {
		return "", err
	}
	switch {
	case args[0] == "-json" && args[1] == "address":
		name := args[len(args)-1]
		link, ok := f.interfaces[name]
		if !ok {
			return "", fmt.Errorf("Device %q does not exist", name)
		}
		entry := ipAddress{IfName: name, OperState: link.operState}
		for _, address := range link.addresses {
			prefix := netip.MustParsePrefix(address)
			entry.AddrInfo = append(entry.AddrInfo, struct {
				Family    string `json:"family"`
				Local     string `json:"local"`
				PrefixLen int    `json:"prefixlen"`
			}{Family: "inet", Local: prefix.Addr().String(), PrefixLen: prefix.Bits()})
		}
		raw, err := json.Marshal([]ipAddress{entry})
		return string(raw), err
	case args[0] == "address" && args[1] == "add":
		name := args[len(args)-1]
		link, ok := f.interfaces[name]
		if !ok {
			return "", fmt.Errorf("Device %q does not exist", name)
		}
		if f.deaf[name] {
			return "", nil
		}
		link.addresses = append(link.addresses, args[2])
		return "", nil
	case args[0] == "address" && args[1] == "del":
		name := args[len(args)-1]
		link, ok := f.interfaces[name]
		if !ok {
			return "", fmt.Errorf("Device %q does not exist", name)
		}
		if f.deaf[name] {
			return "", nil
		}
		kept := link.addresses[:0]
		for _, address := range link.addresses {
			if address != args[2] {
				kept = append(kept, address)
			}
		}
		link.addresses = kept
		return "", nil
	}
	return "", fmt.Errorf("the fake does not know %q", joined)
}

func testVIPHost(t *testing.T) (*hostOps, *fakeIP, *fakeARP) {
	t.Helper()
	host, _ := testHostOps(t, newFakeSystemd())
	ip := newFakeIP()
	ip.interfaces["kv-dract-a"] = &fakeLink{operState: "up"}
	arp := &fakeARP{}
	host.run = ip.run
	host.arp = arp
	return host, ip, arp
}

var testVIP = DeclaredVIP{Name: "pg-vip", Address: "192.0.2.50/24", Interface: "kv-dract-a"}

// An address goes on, the neighbours are told, and the interface is read back.
func TestVIPAddProvesTheAddressIsThere(t *testing.T) {
	host, ip, arp := testVIPHost(t)
	facts, err := host.VIPAdd(context.Background(), testVIP)
	if err != nil {
		t.Fatalf("add: %v (%v)", err, facts)
	}
	if facts["outcome"] != "added" || facts["announced"] != "true" || facts["probe"] != "no-answer" {
		t.Fatalf("facts = %v", facts)
	}
	if arp.probes != 1 || arp.announces != 1 {
		t.Fatalf("probes = %d announces = %d", arp.probes, arp.announces)
	}
	if len(ip.interfaces["kv-dract-a"].addresses) != 1 {
		t.Fatalf("addresses = %v", ip.interfaces["kv-dract-a"].addresses)
	}
	// Nothing persistent was written, and the answer says so: a server that
	// was fenced must not come back holding the service address.
	if facts["persistent"] != "false" {
		t.Errorf("persistent = %q", facts["persistent"])
	}
}

// The one failure this action exists to avoid: another host already answers
// for the address, so it is refused and nothing is added.
func TestVIPAddRefusesWhenAnotherHostAnswers(t *testing.T) {
	host, ip, arp := testVIPHost(t)
	arp.answeredBy = "52:54:00:aa:bb:cc"
	facts, err := host.VIPAdd(context.Background(), testVIP)
	var refusal Refusal
	if err == nil || !asRefusal(err, &refusal) {
		t.Fatalf("err = %v", err)
	}
	if facts["outcome"] != "not-added" || facts["answeredBy"] != "52:54:00:aa:bb:cc" {
		t.Fatalf("facts = %v", facts)
	}
	if len(ip.interfaces["kv-dract-a"].addresses) != 0 {
		t.Fatalf("the address was added anyway: %v", ip.interfaces["kv-dract-a"].addresses)
	}
	if arp.announces != 0 {
		t.Error("a move nobody made was announced")
	}
}

// A probe that could not be made is not an answer of "nobody holds it". An
// address whose owner cannot be checked is not added.
func TestVIPAddRefusesWhenTheProbeCannotBeMade(t *testing.T) {
	host, ip, _ := testVIPHost(t)
	host.arp = &fakeARP{probeErr: errors.New("no packet socket")}
	facts, err := host.VIPAdd(context.Background(), testVIP)
	var refusal Refusal
	if err == nil || !asRefusal(err, &refusal) {
		t.Fatalf("err = %v", err)
	}
	if facts["probe"] != "unreadable" {
		t.Fatalf("facts = %v", facts)
	}
	if len(ip.interfaces["kv-dract-a"].addresses) != 0 {
		t.Fatal("the address was added without the probe")
	}
}

// An address that is already here converges rather than failing, and the
// announcement goes out again: the reason for the second ask may be that the
// neighbours never heard the first.
func TestVIPAddOnAnAddressAlreadyHereConverges(t *testing.T) {
	host, ip, arp := testVIPHost(t)
	ip.interfaces["kv-dract-a"].addresses = []string{"192.0.2.50/24"}
	facts, err := host.VIPAdd(context.Background(), testVIP)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if facts["outcome"] != "already-present" {
		t.Fatalf("facts = %v", facts)
	}
	if arp.probes != 0 {
		t.Error("an address this host already holds was probed for")
	}
	if arp.announces != 1 {
		t.Error("the move was not announced again")
	}
}

// An interface that is down answers for nothing, so an address on it is a
// recovery that looks like it worked and did not.
func TestVIPAddRefusesADownInterface(t *testing.T) {
	host, ip, _ := testVIPHost(t)
	ip.interfaces["kv-dract-a"].operState = "down"
	facts, err := host.VIPAdd(context.Background(), testVIP)
	var refusal Refusal
	if err == nil || !asRefusal(err, &refusal) {
		t.Fatalf("err = %v", err)
	}
	if facts["linkState"] != "DOWN" {
		t.Fatalf("facts = %v", facts)
	}
}

func TestVIPAddRefusesAnInterfaceThatIsNotThere(t *testing.T) {
	host, _, _ := testVIPHost(t)
	_, err := host.VIPAdd(context.Background(), DeclaredVIP{Name: "pg-vip", Address: "192.0.2.50/24", Interface: "kv-dract-z"})
	var refusal Refusal
	if err == nil || !asRefusal(err, &refusal) {
		t.Fatalf("err = %v", err)
	}
}

// An add that exits zero and puts nothing on the interface is a failure. The
// read-back is the only thing that can tell.
func TestVIPAddThatChangesNothingFails(t *testing.T) {
	host, ip, _ := testVIPHost(t)
	ip.deaf["kv-dract-a"] = true
	facts, err := host.VIPAdd(context.Background(), testVIP)
	if err == nil {
		t.Fatal("an add that changed nothing was reported as a success")
	}
	if facts["outcome"] != "not-added" {
		t.Fatalf("facts = %v", facts)
	}
}

// A failed announcement is not a failed add: the address is on the interface
// and answering. It is reported so an operator who sees traffic still going
// to the old host knows why.
func TestAFailedAnnouncementIsReportedAndNotFatal(t *testing.T) {
	host, _, arp := testVIPHost(t)
	arp.announceErr = errors.New("no packet socket")
	facts, err := host.VIPAdd(context.Background(), testVIP)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if facts["outcome"] != "added" || facts["announced"] != "false" || facts["announceError"] == "" {
		t.Fatalf("facts = %v", facts)
	}
}

func TestVIPRemoveProvesTheAddressIsGone(t *testing.T) {
	host, ip, _ := testVIPHost(t)
	ip.interfaces["kv-dract-a"].addresses = []string{"192.0.2.50/24"}
	facts, err := host.VIPRemove(context.Background(), testVIP)
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if facts["outcome"] != "removed" {
		t.Fatalf("facts = %v", facts)
	}
	if len(ip.interfaces["kv-dract-a"].addresses) != 0 {
		t.Fatalf("addresses = %v", ip.interfaces["kv-dract-a"].addresses)
	}
}

// A remove of an address that is not here converges, so an undo that runs
// twice is safe.
func TestVIPRemoveOfAnAbsentAddressConverges(t *testing.T) {
	host, _, _ := testVIPHost(t)
	facts, err := host.VIPRemove(context.Background(), testVIP)
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if facts["outcome"] != "already-absent" {
		t.Fatalf("facts = %v", facts)
	}
}

func TestVIPRemoveThatChangesNothingFails(t *testing.T) {
	host, ip, _ := testVIPHost(t)
	ip.interfaces["kv-dract-a"].addresses = []string{"192.0.2.50/24"}
	ip.deaf["kv-dract-a"] = true
	facts, err := host.VIPRemove(context.Background(), testVIP)
	if err == nil {
		t.Fatal("a removal that changed nothing was reported as a success")
	}
	if facts["outcome"] != "not-removed" {
		t.Fatalf("facts = %v", facts)
	}
}
