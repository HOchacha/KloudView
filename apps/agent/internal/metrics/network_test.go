package metrics

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A hypervisor: two NICs bonded, a VLAN on the bond, a bridge for guests, a
// VM's tap on the bridge, and a container's veth.
func fakeHost(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	class := filepath.Join(root, "class", "net")
	if err := os.MkdirAll(class, 0o755); err != nil {
		t.Fatal(err)
	}
	device := func(name, under string, extra ...string) {
		dir := filepath.Join(root, "devices", under, "net", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, entry := range extra {
			if entry == "vlan" {
				if err := os.WriteFile(filepath.Join(dir, "uevent"), []byte("DEVTYPE=vlan\nINTERFACE="+name+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.MkdirAll(filepath.Join(dir, entry), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(dir, filepath.Join(class, name)); err != nil {
			t.Fatal(err)
		}
	}
	device("lo", "virtual")
	device("eno1", "pci0000:00/0000:00:1f.6")
	device("eno2", "pci0000:00/0000:00:1f.7")
	device("bond0", "virtual", "bonding")
	device("bond0.100", "virtual", "vlan")
	device("br0", "virtual", "bridge")
	device("vnet0", "virtual")
	device("veth1a2b", "virtual")

	proc := filepath.Join(root, "net_dev")
	// Bytes leave a VM on vnet0, cross br0 and the bond, and go out the NICs:
	// the same 300 is on every hop.
	content := `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 5000 0 0 0 0 0 0 0 5000 0 0 0 0 0 0 0
  eno1: 100 0 0 0 0 0 0 0 200 0 0 0 0 0 0 0
  eno2: 50 0 0 0 0 0 0 0 100 0 0 0 0 0 0 0
 bond0: 150 0 0 0 0 0 0 0 300 0 0 0 0 0 0 0
bond0.100: 150 0 0 0 0 0 0 0 300 0 0 0 0 0 0 0
   br0: 150 0 0 0 0 0 0 0 300 0 0 0 0 0 0 0
 vnet0: 300 0 0 0 0 0 0 0 150 0 0 0 0 0 0 0
veth1a2b: 7 0 0 0 0 0 0 0 9 0 0 0 0 0 0 0
`
	if err := os.WriteFile(proc, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return proc, class
}

func TestInterfacesAreClassifiedFromSysfs(t *testing.T) {
	proc, class := fakeHost(t)
	kinds := map[string]string{}
	for _, item := range readInterfaces(proc, class) {
		kinds[item.Name] = item.Kind
	}
	want := map[string]string{
		"lo": KindLoopback, "eno1": KindPhysical, "eno2": KindPhysical, "bond0": KindBond,
		"bond0.100": KindVLAN, "br0": KindBridge, "vnet0": KindVirtual, "veth1a2b": KindVirtual,
	}
	for name, kind := range want {
		if kinds[name] != kind {
			t.Errorf("%s = %q, want %q", name, kinds[name], kind)
		}
	}
}

// A byte that crossed a tap, a bridge, a VLAN, a bond and a NIC is one byte.
// Summing every interface counted guest traffic five times over, so the hosts
// that forward the most looked the busiest by a multiple.
func TestNodeThroughputCountsUplinksOnce(t *testing.T) {
	proc, class := fakeHost(t)
	rx, tx := nodeTotals(readInterfaces(proc, class))
	if rx != 150 || tx != 300 {
		t.Fatalf("node totals = %d/%d, want the two NICs alone: 150/300", rx, tx)
	}
}

// An agent that sees no hardware, such as one in its own network namespace,
// still reports what it can see.
func TestNodeThroughputWithoutAPhysicalNICFallsBackToEverything(t *testing.T) {
	items := []Interface{
		{Name: "lo", Kind: KindLoopback, RxBytes: 1000, TxBytes: 1000},
		{Name: "eth0", Kind: KindVirtual, RxBytes: 40, TxBytes: 60},
	}
	if rx, tx := nodeTotals(items); rx != 40 || tx != 60 {
		t.Fatalf("fallback totals = %d/%d, want 40/60", rx, tx)
	}
}

// nicLink writes what sysfs says about a NIC's link: whether it is connected
// and how fast it negotiated, in Mb/s. An empty value leaves the file out, as
// a driver that cannot answer does.
func nicLink(t *testing.T, sysNet, name, carrier, speed string) {
	t.Helper()
	if carrier != "" {
		writeFile(t, filepath.Join(sysNet, name, "carrier"), carrier+"\n")
	}
	if speed != "" {
		writeFile(t, filepath.Join(sysNet, name, "speed"), speed+"\n")
	}
}

// all is a NIC set's readings as one list, rates then capacity.
func (s uplinkReadingSet) all() []reading {
	return append(append([]reading{}, s.rates...), s.capacity...)
}

func uplinkValues(readings []reading) map[string]float64 {
	values := map[string]float64{}
	for _, item := range readings {
		values[item.name] = item.value
	}
	return values
}

func TestUplinkRatesArePerNICAndWaitForASecondReading(t *testing.T) {
	sysNet := t.TempDir()
	previous := map[string]interfaceReading{}
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	first := []Interface{
		{Name: "eno1", Kind: KindPhysical, RxBytes: 1000, TxBytes: 2000},
		{Name: "br0", Kind: KindBridge, RxBytes: 1000, TxBytes: 2000},
	}
	if values := uplinkReadings(sysNet, first, previous, start).all(); len(values) != 0 {
		t.Fatalf("first reading = %v, want nothing until there is a second", values)
	}
	second := []Interface{
		{Name: "eno1", Kind: KindPhysical, RxBytes: 21000, TxBytes: 2000},
		{Name: "br0", Kind: KindBridge, RxBytes: 9000, TxBytes: 9000},
	}
	readings := uplinkReadings(sysNet, second, previous, start.Add(10*time.Second)).all()
	values := uplinkValues(readings)
	if values["net_rx_eno1"] != 2000 || values["net_tx_eno1"] != 0 {
		t.Fatalf("eno1 rates = %v, want rx 2000 B/s and tx 0", values)
	}
	if len(readings) != 2 {
		t.Fatalf("readings = %v, want the uplink's throughput alone: sysfs reports it no speed", readings)
	}
	// A counter that went backwards is a reset, not negative traffic.
	reset := []Interface{{Name: "eno1", Kind: KindPhysical, RxBytes: 10, TxBytes: 10}}
	if values := uplinkReadings(sysNet, reset, previous, start.Add(20*time.Second)).all(); len(values) != 0 {
		t.Fatalf("after a reset = %v, want nothing", values)
	}
}

// What the switch port is carrying is the busier direction against the link,
// not both directions added: the link runs at its full speed each way at once.
// Adding them read a half-loaded port as saturated.
func TestUplinkUtilisationIsTheBusierDirectionAgainstTheLinkSpeed(t *testing.T) {
	sysNet := t.TempDir()
	nicLink(t, sysNet, "eno1", "1", "1000") // 1 Gb/s, which is 125 MB/s
	previous := map[string]interfaceReading{}
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	uplinkReadings(sysNet, []Interface{{Name: "eno1", Kind: KindPhysical}}, previous, start)
	// 12.5 MB/s in and 6.25 MB/s out over ten seconds: 10% of the link one
	// way, 5% the other. Added together they would read 15%.
	busy := []Interface{{Name: "eno1", Kind: KindPhysical, RxBytes: 125_000_000, TxBytes: 62_500_000}}
	readings := uplinkReadings(sysNet, busy, previous, start.Add(10*time.Second)).all()
	want := []reading{
		{"net_rx_eno1", 12_500_000}, {"net_tx_eno1", 6_250_000},
		{"net_util_eno1", 10}, {"link_speed_eno1", 125_000_000},
	}
	// Throughput comes first so the sample's 64-value cap never leaves a NIC a
	// speed and no traffic.
	if fmt.Sprint(readings) != fmt.Sprint(want) {
		t.Fatalf("eno1 readings = %v, want %v", readings, want)
	}
}

// A NIC whose capacity is unknown reports what it moved and nothing more:
// a guessed speed would show headroom that may not be there.
func TestUplinkWithoutAKnownSpeedReportsNoUtilisation(t *testing.T) {
	sysNet := t.TempDir()
	nicLink(t, sysNet, "eno1", "1", "-1")   // link up, driver does not know
	nicLink(t, sysNet, "eno2", "1", "0")    // link up, nothing negotiated
	nicLink(t, sysNet, "eno3", "0", "1000") // cable out: the speed is stale
	nicLink(t, sysNet, "eno4", "1", "")     // no speed file at all
	nicLink(t, sysNet, "eno5", "", "1000")  // administratively down
	items := []Interface{
		{Name: "eno1", Kind: KindPhysical}, {Name: "eno2", Kind: KindPhysical},
		{Name: "eno3", Kind: KindPhysical}, {Name: "eno4", Kind: KindPhysical},
		{Name: "eno5", Kind: KindPhysical},
	}
	previous := map[string]interfaceReading{}
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	uplinkReadings(sysNet, items, previous, start)
	for i := range items {
		items[i].RxBytes, items[i].TxBytes = 1000, 1000
	}
	readings := uplinkReadings(sysNet, items, previous, start.Add(10*time.Second)).all()
	for _, item := range readings {
		if strings.HasPrefix(item.name, "net_util_") || strings.HasPrefix(item.name, "link_speed_") {
			t.Errorf("%s = %v, want no capacity reading for a NIC with none", item.name, item.value)
		}
	}
	if len(readings) != 2*len(items) {
		t.Fatalf("readings = %v, want each NIC's rx and tx", readings)
	}
}

// A rate a hair over the nominal speed is framing overhead, not a port at
// 103%. A share stops at 100, which is also where the catalog caps a rule.
func TestUplinkUtilisationStopsAtOneHundred(t *testing.T) {
	sysNet := t.TempDir()
	nicLink(t, sysNet, "eno1", "1", "1000")
	previous := map[string]interfaceReading{}
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	uplinkReadings(sysNet, []Interface{{Name: "eno1", Kind: KindPhysical}}, previous, start)
	over := []Interface{{Name: "eno1", Kind: KindPhysical, RxBytes: 2_000_000_000}}
	if got := uplinkValues(uplinkReadings(sysNet, over, previous, start.Add(10*time.Second)).all())["net_util_eno1"]; got != 100 {
		t.Fatalf("net_util_eno1 = %v, want 100", got)
	}
}

// Eight NICs is the bound, and a NIC takes four readings, so the readings a
// sample carries for its uplinks stay under the server's 64-value cap.
func TestUplinkReadingsCoverAtMostEightNICs(t *testing.T) {
	sysNet := t.TempDir()
	var items []Interface
	for i := range 12 {
		name := fmt.Sprintf("eno%d", i)
		nicLink(t, sysNet, name, "1", "1000")
		items = append(items, Interface{Name: name, Kind: KindPhysical, RxBytes: 1000})
	}
	previous := map[string]interfaceReading{}
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	uplinkReadings(sysNet, items, previous, start)
	for i := range items {
		items[i].RxBytes = 2000
	}
	readings := uplinkReadings(sysNet, items, previous, start.Add(10*time.Second)).all()
	if len(readings) != 4*maxUplinkReadings {
		t.Fatalf("readings = %d, want four for each of %d NICs", len(readings), maxUplinkReadings)
	}
}

func TestReadingNamesAreWhatTheServerAccepts(t *testing.T) {
	for name, want := range map[string]string{"eno1": "eno1", "enp3s0f0": "enp3s0f0", "eth-Uplink.2": "eth_uplink_2"} {
		if got := readingName(name); got != want {
			t.Errorf("readingName(%q) = %q, want %q", name, got, want)
		}
	}
}

// A host with many NICs and mounts fills the 64-value cap once link speed and
// utilisation are added. They are the newest readings, so they are what the
// cap drops: every reading the same host sent before, which an alert rule may
// name, still goes out.
func TestTheCapDropsLinkCapacityBeforeAnyOlderReading(t *testing.T) {
	collect := func(speed string) map[string]float64 {
		root := t.TempDir()
		used := map[string][2]uint64{"/": {500, 50}}
		var mounts strings.Builder
		mounts.WriteString("25 1 252:1 / / rw - ext4 /dev/vda1 rw\n")
		for i := range 3 {
			point := fmt.Sprintf("/data%02d", i)
			fmt.Fprintf(&mounts, "%d 25 8:%d / %s rw - xfs /dev/sd%c rw\n", 30+i, 16*(i+1), point, 'b'+i)
			used[point] = [2]uint64{100, 10}
		}
		writeFile(t, filepath.Join(root, "proc/self/mountinfo"), mounts.String())
		sysNet := filepath.Join(root, "sys/class/net")
		writeNICs := func(bytes uint64) {
			var dev strings.Builder
			dev.WriteString("Inter-|   Receive\n face |bytes\n")
			for i := range maxUplinkReadings {
				name := fmt.Sprintf("eno%d", i)
				fmt.Fprintf(&dev, "%s: %d 0 0 0 0 0 0 0 %d 0 0 0 0 0 0 0\n", name, bytes, bytes)
				nicLink(t, sysNet, name, "1", speed)
				for _, counter := range []string{"rx_errors", "tx_errors", "rx_dropped", "tx_dropped"} {
					writeFile(t, filepath.Join(sysNet, name, "statistics", counter), "0\n")
				}
			}
			writeFile(t, filepath.Join(root, "proc/net/dev"), dev.String())
		}
		writeNICs(1000)
		collector := newCollector(root, fakeStatfs(used), time.Second)
		writeNICs(2000)
		return collector.Collect().Values
	}
	before := collect("") // no speed: what a host sent before link capacity
	if len(before) >= maxReadings {
		t.Fatalf("baseline carries %d readings; it must fit under the cap of %d", len(before), maxReadings)
	}
	after := collect("1000")
	if len(after) != maxReadings {
		t.Fatalf("sample carries %d readings, want the cap of %d for this test to mean anything", len(after), maxReadings)
	}
	for name := range before {
		if _, ok := after[name]; !ok {
			t.Errorf("%s was dropped; only link capacity may give way", name)
		}
	}
	for name := range after {
		if _, old := before[name]; !old && !strings.HasPrefix(name, "net_util_") && !strings.HasPrefix(name, "link_speed_") {
			t.Errorf("%s is new and is not link capacity", name)
		}
	}
}
