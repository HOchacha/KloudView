package metrics

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Interface kinds, as sysfs describes them.
const (
	KindLoopback = "loopback"
	KindPhysical = "physical"
	KindBond     = "bond"
	KindBridge   = "bridge"
	KindVLAN     = "vlan"
	KindVirtual  = "virtual"
)

// Interface is one network device's cumulative byte counters.
type Interface struct {
	Name    string
	Kind    string
	RxBytes uint64
	TxBytes uint64
}

// Uplink reports whether traffic on the interface has left (or arrived at)
// the machine. Only a device with hardware behind it does: a bridge, a bond,
// a VLAN, a veth or a tap carries traffic that is counted again on the
// physical port it ends up on.
func (i Interface) Uplink() bool { return i.Kind == KindPhysical }

// maxUplinkReadings bounds the NICs the per-NIC readings cover; the server
// caps a sample at 64 named readings, and one NIC takes up to four of them.
const maxUplinkReadings = 8

const (
	procNetDev  = "/proc/net/dev"
	sysClassNet = "/sys/class/net"
)

// readInterfaces parses /proc/net/dev and classifies each device through
// sysfs. Either file missing yields what could be read.
func readInterfaces(procPath, sysPath string) []Interface {
	data, err := os.ReadFile(procPath)
	if err != nil {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) < 3 {
		return nil
	}
	items := []Interface{}
	for _, line := range lines[2:] {
		name, counters, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		name = strings.TrimSpace(name)
		fields := strings.Fields(counters)
		if name == "" || len(fields) < 9 {
			continue
		}
		rx, _ := strconv.ParseUint(fields[0], 10, 64)
		tx, _ := strconv.ParseUint(fields[8], 10, 64)
		items = append(items, Interface{Name: name, Kind: interfaceKind(sysPath, name), RxBytes: rx, TxBytes: tx})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

// interfaceKind reads what a device is from sysfs. A device with no hardware
// behind it resolves under /sys/devices/virtual/net; anything else, a virtio
// NIC in a guest included, is physical.
func interfaceKind(sysPath, name string) string {
	if name == "lo" {
		return KindLoopback
	}
	dir := filepath.Join(sysPath, name)
	if exists(filepath.Join(dir, "bridge")) {
		return KindBridge
	}
	if exists(filepath.Join(dir, "bonding")) {
		return KindBond
	}
	if uevent, err := os.ReadFile(filepath.Join(dir, "uevent")); err == nil && strings.Contains(string(uevent), "DEVTYPE=vlan") {
		return KindVLAN
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return KindVirtual
	}
	if strings.Contains(filepath.ToSlash(resolved), "/devices/virtual/") {
		return KindVirtual
	}
	return KindPhysical
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// nodeTotals is the node's throughput counters: its uplinks, so a byte that
// crossed a tap, a bridge and a NIC is counted once. A machine that sees no
// physical NIC, such as an agent inside its own network namespace, falls back
// to every non-loopback device, which is all it can see.
func nodeTotals(items []Interface) (rx, tx uint64) {
	uplinks := false
	for _, item := range items {
		if item.Uplink() {
			uplinks = true
			break
		}
	}
	for _, item := range items {
		if item.Kind == KindLoopback || uplinks && !item.Uplink() {
			continue
		}
		rx += item.RxBytes
		tx += item.TxBytes
	}
	return rx, tx
}

// readingName turns an interface name into part of a reading name the server
// accepts: lowercase letters, digits and underscores.
func readingName(name string) string {
	var out strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			out.WriteRune(r)
		} else {
			out.WriteRune('_')
		}
	}
	return out.String()
}

type interfaceReading struct {
	rx, tx uint64
	at     time.Time
}

// uplinkReadings is what each uplink carried since the previous reading and
// what it is able to carry, as named readings: net_rx_<nic> and net_tx_<nic>
// in bytes per second, net_util_<nic>, the share of the link in use, and
// link_speed_<nic>, the link itself in bytes per second.
//
// Utilisation is the busier direction, never rx plus tx. A full-duplex link
// carries its full speed each way at the same time, so adding the directions
// reads up to twice the load the switch port is really under: a 1 Gb/s NIC
// sending and receiving 500 Mb/s is at 50%, not saturated.
//
// A NIC seen for the first time, or whose counter went backwards (a driver
// reload), waits for its next reading. A NIC with no carrier, or whose driver
// does not report a speed, sends its throughput alone: there is no capacity to
// measure it against, and a speed sysfs kept from before the cable came out
// would read as headroom the port does not have.
//
// Throughput and capacity come back apart because they rank apart under the
// sample's cap: throughput stands where it always has, and capacity goes
// last, so a host with many NICs, mounts and disks loses the newest readings
// and never one an existing alert rule reads. Within capacity a NIC's share
// and speed stay side by side, so the cap cuts whole NICs.
func uplinkReadings(sysNet string, items []Interface, previous map[string]interfaceReading, now time.Time) uplinkReadingSet {
	var out uplinkReadingSet
	sent := 0
	for _, item := range items {
		if !item.Uplink() {
			continue
		}
		last, seen := previous[item.Name]
		previous[item.Name] = interfaceReading{rx: item.RxBytes, tx: item.TxBytes, at: now}
		if !seen || sent >= maxUplinkReadings {
			continue
		}
		seconds := now.Sub(last.at).Seconds()
		if seconds <= 0 || item.RxBytes < last.rx || item.TxBytes < last.tx {
			continue
		}
		name := readingName(item.Name)
		rx := float64(item.RxBytes-last.rx) / seconds
		tx := float64(item.TxBytes-last.tx) / seconds
		out.rates = append(out.rates, reading{"net_rx_" + name, rx}, reading{"net_tx_" + name, tx})
		dir := filepath.Join(sysNet, item.Name)
		if up, _ := readCarrier(dir); up {
			if speed, ok := linkSpeedBytes(dir); ok {
				// A reading is a share, so it stops at 100: a rate a hair over
				// the nominal speed is framing overhead, not 103% of a port.
				out.capacity = append(out.capacity,
					reading{"net_util_" + name, min(max(rx, tx)/speed*100, 100)},
					reading{"link_speed_" + name, speed})
			}
		}
		sent++
	}
	return out
}

type uplinkReadingSet struct {
	rates    []reading // net_rx_<nic>, net_tx_<nic>
	capacity []reading // net_util_<nic>, link_speed_<nic>
}

// linkSpeedBytes is a NIC's negotiated link speed, in bytes per second. sysfs
// reports it in Mb/s, and -1 or 0 for a NIC whose driver does not know it; a
// NIC that is down refuses the read outright.
func linkSpeedBytes(dir string) (float64, bool) {
	data, err := os.ReadFile(filepath.Join(dir, "speed"))
	if err != nil {
		return 0, false
	}
	mbit, err := strconv.ParseFloat(strings.TrimSpace(string(data)), 64)
	if err != nil || mbit <= 0 {
		return 0, false
	}
	// A megabit is a million bits, the way the NIC is sold: 1000 Mb/s of link
	// is 125 MB/s of payload.
	return mbit * 1e6 / 8, true
}
