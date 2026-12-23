package metrics

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// nicCounters is a NIC's cumulative errors and drops, both directions summed,
// and its received CRC errors where the driver counts them.
type nicCounters struct {
	errors, drops, crc uint64
	hasCRC             bool
	at                 time.Time
}

type linkReadingSet struct {
	scalars []reading // link_down
	nics    []reading // link_<nic>, nic_errors_<nic>, nic_drops_<nic>, nic_crc_<nic>
}

// linkReadings is each physical NIC's carrier, and its errors, drops and CRC
// errors per second since the previous reading. A counter that went down was
// reset, by a driver reload or a wrap, so that NIC sends no rate this time.
//
// A NIC that is administratively down has no carrier to read. It was taken
// down, or never brought up, on purpose, so it is left out rather than
// counted in link_down: link_down counts NICs that are up and have lost their
// cable or their switch port.
func linkReadings(sysNet string, items []Interface, previous map[string]nicCounters, now time.Time) linkReadingSet {
	var out linkReadingSet
	down, carriers := 0, false
	for _, item := range items {
		if !item.Uplink() {
			continue
		}
		dir := filepath.Join(sysNet, item.Name)
		name := readingName(item.Name)
		if up, known := readCarrier(dir); known {
			carriers = true
			value := 1.0
			if !up {
				down++
				value = 0
			}
			out.nics = append(out.nics, reading{"link_" + name, value})
		}
		counters, ok := readNICCounters(dir)
		if !ok {
			continue
		}
		counters.at = now
		last, seen := previous[item.Name]
		previous[item.Name] = counters
		seconds := now.Sub(last.at).Seconds()
		if !seen || seconds <= 0 || counters.errors < last.errors || counters.drops < last.drops {
			continue
		}
		out.nics = append(out.nics,
			reading{"nic_errors_" + name, float64(counters.errors-last.errors) / seconds},
			reading{"nic_drops_" + name, float64(counters.drops-last.drops) / seconds})
		if counters.hasCRC && last.hasCRC && counters.crc >= last.crc {
			out.nics = append(out.nics, reading{"nic_crc_" + name, float64(counters.crc-last.crc) / seconds})
		}
	}
	if carriers {
		out.scalars = []reading{{"link_down", float64(down)}}
	}
	return out
}

// readCarrier reports whether a NIC has a carrier, and whether sysfs said at
// all: a NIC that is administratively down has no carrier to read.
func readCarrier(dir string) (up, known bool) {
	data, err := os.ReadFile(filepath.Join(dir, "carrier"))
	if err != nil {
		return false, false
	}
	return strings.TrimSpace(string(data)) == "1", true
}

func readNICCounters(dir string) (nicCounters, bool) {
	var values [4]uint64
	for i, file := range []string{"rx_errors", "tx_errors", "rx_dropped", "tx_dropped"} {
		data, err := os.ReadFile(filepath.Join(dir, "statistics", file))
		if err != nil {
			return nicCounters{}, false
		}
		if values[i], err = strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64); err != nil {
			return nicCounters{}, false
		}
	}
	counters := nicCounters{errors: values[0] + values[1], drops: values[2] + values[3]}
	// Virtual and some wireless drivers have no CRC counter; such a NIC still
	// sends its errors and drops.
	if data, err := os.ReadFile(filepath.Join(dir, "statistics", "rx_crc_errors")); err == nil {
		counters.crc, err = strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
		counters.hasCRC = err == nil
	}
	return counters, true
}
