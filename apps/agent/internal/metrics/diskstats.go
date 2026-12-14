package metrics

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// diskTicks is each disk's io_ticks, milliseconds spent with I/O in flight,
// at one reading.
type diskTicks struct {
	ticks map[string]uint64
	at    time.Time
}

type diskReadings struct {
	scalars []reading // disk_util_max
	devices []reading // disk_util_<dev>
	next    diskTicks
}

// diskUtilisation is the share of time each physical disk was busy since the
// previous reading, from /proc/diskstats. 100 means the disk always had a
// request in flight. A disk seen for the first time, or whose counter went
// backwards, waits for its next reading.
func diskUtilisation(root string, previous diskTicks, now time.Time) diskReadings {
	out := diskReadings{next: diskTicks{ticks: map[string]uint64{}, at: now}}
	data, err := os.ReadFile(filepath.Join(root, "proc/diskstats"))
	if err != nil {
		return out
	}
	elapsed := float64(now.Sub(previous.at).Milliseconds())
	busiest, any := 0.0, false
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 13 || !physicalDisk(root, fields[2]) {
			continue
		}
		name := fields[2]
		ticks, err := strconv.ParseUint(fields[12], 10, 64)
		if err != nil {
			continue
		}
		out.next.ticks[name] = ticks
		last, seen := previous.ticks[name]
		if !seen || elapsed <= 0 || ticks < last {
			continue
		}
		busy := min(float64(ticks-last)/elapsed*100, 100)
		out.devices = append(out.devices, reading{"disk_util_" + readingName(name), busy})
		busiest, any = max(busiest, busy), true
	}
	sort.Slice(out.devices, func(i, j int) bool { return out.devices[i].name < out.devices[j].name })
	if any {
		out.scalars = []reading{{"disk_util_max", busiest}}
	}
	return out
}

// physicalDisk reports whether name is a whole disk with hardware behind it.
// A partition is not in /sys/block, and its time is already its disk's.
// loop, ram, zram, nbd, md and dm devices resolve under /devices/virtual:
// they are stacked on a physical disk that is read on its own, and dm-N is
// numbered at boot, so a rule on one would follow whichever volume got the
// number. An optical or floppy drive is hardware but never the bottleneck.
func physicalDisk(root, name string) bool {
	if strings.HasPrefix(name, "sr") || strings.HasPrefix(name, "fd") {
		return false
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, "sys/block", name))
	if err != nil {
		return false
	}
	return !strings.Contains(filepath.ToSlash(resolved), "/devices/virtual/")
}
