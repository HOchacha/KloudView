package metrics

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Sample struct {
	CPU, Memory, Disk    float64
	NetworkRx, NetworkTx uint64
	// Values are named readings beyond the five above. docs/agent-installation.md
	// lists them.
	Values map[string]float64
}

// reading is one named value. Readers return them in the order they should
// survive the cap, so a slice and not a map.
type reading struct {
	name  string
	value float64
}

// maxReadings is the most named readings the server accepts in one sample.
// One more and it refuses the whole sample, so the node would look silent.
const maxReadings = 64

// keepReadings takes groups of readings most important first and keeps the
// first maxReadings distinct names.
func keepReadings(groups ...[]reading) map[string]float64 {
	values := map[string]float64{}
	for _, group := range groups {
		for _, item := range group {
			if len(values) == maxReadings {
				return values
			}
			if _, taken := values[item.name]; !taken {
				values[item.name] = item.value
			}
		}
	}
	return values
}

type Collector struct {
	root       string
	statfs     statfsFunc
	nfsTimeout time.Duration
	cpu        cpuTimes
	interfaces map[string]interfaceReading
	nics       map[string]nicCounters
	disks      diskTicks
	nfs        *nfsProbe
}

func NewCollector() *Collector {
	return newCollector("/", syscall.Statfs, 2*time.Second)
}

func newCollector(root string, statfs statfsFunc, nfsTimeout time.Duration) *Collector {
	c := &Collector{
		root: root, statfs: statfs, nfsTimeout: nfsTimeout,
		cpu:        cpuCounters(root),
		interfaces: map[string]interfaceReading{},
		nics:       map[string]nicCounters{},
		nfs:        newNFSProbe(),
	}
	now := time.Now()
	interfaces := readInterfaces(c.path(procNetDev), c.path(sysClassNet))
	uplinkRates(interfaces, c.interfaces, now)
	linkReadings(c.path(sysClassNet), interfaces, c.nics, now)
	c.disks = diskUtilisation(root, diskTicks{}, now).next
	return c
}

func (c *Collector) path(name string) string { return filepath.Join(c.root, name) }

func (c *Collector) Collect() Sample {
	now := time.Now()
	cpu := cpuCounters(c.root)
	busy := percentFromCounters(c.cpu.total, c.cpu.idle, cpu.total, cpu.idle)
	iowait := iowaitReading(c.cpu, cpu)
	c.cpu = cpu
	meminfo := readMeminfo(c.path("proc/meminfo"))
	interfaces := readInterfaces(c.path(procNetDev), c.path(sysClassNet))
	rx, tx := nodeTotals(interfaces)
	sample := Sample{CPU: busy, Memory: memoryPercentFromValues(meminfo), Disk: diskPercent(), NetworkRx: rx, NetworkTx: tx}

	mounts, _, _ := readMounts(c.path("proc"))
	filesystems := filesystemUsage(mounts, c.statfs, c.nfs, c.nfsTimeout)
	disks := diskUtilisation(c.root, c.disks, now)
	c.disks = disks.next
	links := linkReadings(c.path(sysClassNet), interfaces, c.nics, now)
	uplinks := sortedReadings(uplinkRates(interfaces, c.interfaces, now))
	values := keepReadings(
		swapReading(meminfo), iowait, filesystems.scalars, disks.scalars, links.scalars, clockReadings(),
		uplinks, filesystems.mounts, links.nics, disks.devices,
	)
	if len(values) > 0 {
		sample.Values = values
	}
	return sample
}

// Add puts in readings from outside the collector, such as ping's, in name
// order while the sample has room under the cap. They rank below every
// reading the collector took, and never replace one.
func (s *Sample) Add(values map[string]float64) {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if s.Values == nil {
			s.Values = map[string]float64{}
		}
		if len(s.Values) >= maxReadings {
			return
		}
		if _, taken := s.Values[name]; !taken {
			s.Values[name] = values[name]
		}
	}
}

func sortedReadings(values map[string]float64) []reading {
	out := make([]reading, 0, len(values))
	for name, value := range values {
		out = append(out, reading{name, value})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

// cpuTimes is the aggregate line of /proc/stat: every column summed, idle,
// and iowait.
type cpuTimes struct{ total, idle, iowait uint64 }

func cpuCounters(root string) cpuTimes {
	data, err := os.ReadFile(filepath.Join(root, "proc/stat"))
	if err != nil {
		return cpuTimes{}
	}
	return parseCPULine(strings.SplitN(string(data), "\n", 2)[0])
}

// iowaitReading is the share of CPU time spent waiting on I/O since the
// previous reading, as cpu_iowait.
func iowaitReading(previous, current cpuTimes) []reading {
	if previous.total == 0 || current.total <= previous.total || current.iowait < previous.iowait {
		return nil
	}
	share := float64(current.iowait-previous.iowait) / float64(current.total-previous.total) * 100
	return []reading{{"cpu_iowait", min(share, 100)}}
}

// parseCPULine turns the aggregate line of /proc/stat into busy-plus-idle and
// idle.
//
// Only field 4 is idle. Field 5 is iowait, and iowait is not rest: the CPU is
// blocked on a disk, which is the machine in trouble. Counting it as idle made
// a host stuck on I/O report low CPU usage, so the one number that would have
// named the problem hid it instead. Steal, two fields further along, has the
// same shape -- time the machine wanted and did not get -- and is already
// counted as busy, which is right.
func parseCPULine(line string) cpuTimes {
	fields := strings.Fields(line)
	if len(fields) < 8 || fields[0] != "cpu" {
		return cpuTimes{}
	}
	var total uint64
	values := make([]uint64, 0, len(fields)-1)
	for _, field := range fields[1:] {
		value, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return cpuTimes{}
		}
		values = append(values, value)
		total += value
	}
	return cpuTimes{total: total, idle: values[3], iowait: values[4]}
}

func percentFromCounters(previousTotal, previousIdle, total, idle uint64) float64 {
	if previousTotal == 0 || total <= previousTotal || idle < previousIdle {
		return 0
	}
	totalDelta := total - previousTotal
	idleDelta := idle - previousIdle
	if idleDelta >= totalDelta {
		return 0
	}
	return float64(totalDelta-idleDelta) / float64(totalDelta) * 100
}

func readMeminfo(path string) map[string]float64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return parseMeminfo(string(data))
}

func parseMeminfo(data string) map[string]float64 {
	values := map[string]float64{}
	scanner := bufio.NewScanner(strings.NewReader(data))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 {
			values[strings.TrimSuffix(fields[0], ":")], _ = strconv.ParseFloat(fields[1], 64)
		}
	}
	return values
}

func memoryPercentFromValues(values map[string]float64) float64 {
	if values["MemTotal"] == 0 {
		return 0
	}
	available := values["MemAvailable"]
	if available == 0 {
		available = values["MemFree"] + values["Buffers"] + values["Cached"] + values["SReclaimable"] - values["Shmem"]
	}
	if available < 0 {
		available = 0
	}
	if available > values["MemTotal"] {
		available = values["MemTotal"]
	}
	return (values["MemTotal"] - available) / values["MemTotal"] * 100
}

// swapReading is swap in use, as swap. A host without swap has no reading.
func swapReading(values map[string]float64) []reading {
	total := values["SwapTotal"]
	if total <= 0 {
		return nil
	}
	used := max(total-values["SwapFree"], 0)
	return []reading{{"swap", min(used/total*100, 100)}}
}

func diskPercent() float64 {
	var stat syscall.Statfs_t
	if err := syscall.Statfs("/", &stat); err != nil || stat.Blocks == 0 {
		return 0
	}
	return float64(stat.Blocks-stat.Bavail) / float64(stat.Blocks) * 100
}
