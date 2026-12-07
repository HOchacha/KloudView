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

// maxUplinkReadings bounds the per-NIC readings sent with each sample; the
// server caps a sample at 64 named readings.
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

// uplinkRates is each uplink's throughput since the previous reading, in
// bytes per second, as named readings: net_rx_<nic> and net_tx_<nic>. A NIC
// seen for the first time, or whose counter went backwards (a driver reload),
// waits for its next reading.
func uplinkRates(items []Interface, previous map[string]interfaceReading, now time.Time) map[string]float64 {
	values := map[string]float64{}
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
		values["net_rx_"+name] = float64(item.RxBytes-last.rx) / seconds
		values["net_tx_"+name] = float64(item.TxBytes-last.tx) / seconds
		sent++
	}
	return values
}
