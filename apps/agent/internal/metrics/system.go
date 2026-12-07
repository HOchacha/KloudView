package metrics

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Sample struct {
	CPU, Memory, Disk    float64
	NetworkRx, NetworkTx uint64
	// Values are named readings beyond the five above: each uplink's rate.
	Values map[string]float64
}

type Collector struct {
	total      uint64
	idle       uint64
	interfaces map[string]interfaceReading
}

func NewCollector() *Collector {
	total, idle := cpuCounters()
	collector := &Collector{total: total, idle: idle, interfaces: map[string]interfaceReading{}}
	uplinkRates(readInterfaces(procNetDev, sysClassNet), collector.interfaces, time.Now())
	return collector
}

func (c *Collector) Collect() Sample {
	total, idle := cpuCounters()
	cpu := percentFromCounters(c.total, c.idle, total, idle)
	c.total, c.idle = total, idle
	interfaces := readInterfaces(procNetDev, sysClassNet)
	rx, tx := nodeTotals(interfaces)
	sample := Sample{CPU: cpu, Memory: memoryPercent(), Disk: diskPercent(), NetworkRx: rx, NetworkTx: tx}
	if values := uplinkRates(interfaces, c.interfaces, time.Now()); len(values) > 0 {
		sample.Values = values
	}
	return sample
}

func cpuCounters() (uint64, uint64) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0
	}
	return parseCPULine(strings.SplitN(string(data), "\n", 2)[0])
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
func parseCPULine(line string) (uint64, uint64) {
	fields := strings.Fields(line)
	if len(fields) < 8 || fields[0] != "cpu" {
		return 0, 0
	}
	var total uint64
	values := make([]uint64, 0, len(fields)-1)
	for _, field := range fields[1:] {
		value, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return 0, 0
		}
		values = append(values, value)
		total += value
	}
	return total, values[3]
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

func memoryPercent() float64 {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	return memoryPercentFromData(string(data))
}

func memoryPercentFromData(data string) float64 {
	values := map[string]float64{}
	scanner := bufio.NewScanner(strings.NewReader(data))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 {
			values[strings.TrimSuffix(fields[0], ":")], _ = strconv.ParseFloat(fields[1], 64)
		}
	}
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

func diskPercent() float64 {
	var stat syscall.Statfs_t
	if err := syscall.Statfs("/", &stat); err != nil || stat.Blocks == 0 {
		return 0
	}
	return float64(stat.Blocks-stat.Bavail) / float64(stat.Blocks) * 100
}
