package metrics

import (
	"os"
	"path/filepath"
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

func TestUplinkRatesArePerNICAndWaitForASecondReading(t *testing.T) {
	previous := map[string]interfaceReading{}
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	first := []Interface{
		{Name: "eno1", Kind: KindPhysical, RxBytes: 1000, TxBytes: 2000},
		{Name: "br0", Kind: KindBridge, RxBytes: 1000, TxBytes: 2000},
	}
	if values := uplinkRates(first, previous, start); len(values) != 0 {
		t.Fatalf("first reading = %v, want nothing until there is a second", values)
	}
	second := []Interface{
		{Name: "eno1", Kind: KindPhysical, RxBytes: 21000, TxBytes: 2000},
		{Name: "br0", Kind: KindBridge, RxBytes: 9000, TxBytes: 9000},
	}
	values := uplinkRates(second, previous, start.Add(10*time.Second))
	if values["net_rx_eno1"] != 2000 || values["net_tx_eno1"] != 0 {
		t.Fatalf("eno1 rates = %v, want rx 2000 B/s and tx 0", values)
	}
	if len(values) != 2 {
		t.Fatalf("readings = %v, want the uplink alone", values)
	}
	// A counter that went backwards is a reset, not negative traffic.
	reset := []Interface{{Name: "eno1", Kind: KindPhysical, RxBytes: 10, TxBytes: 10}}
	if values := uplinkRates(reset, previous, start.Add(20*time.Second)); len(values) != 0 {
		t.Fatalf("after a reset = %v, want nothing", values)
	}
}

func TestReadingNamesAreWhatTheServerAccepts(t *testing.T) {
	for name, want := range map[string]string{"eno1": "eno1", "enp3s0f0": "enp3s0f0", "eth-Uplink.2": "eth_uplink_2"} {
		if got := readingName(name); got != want {
			t.Errorf("readingName(%q) = %q, want %q", name, got, want)
		}
	}
}
