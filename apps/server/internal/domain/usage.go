package domain

import "encoding/json"

// Capacity is what the inventory says a host has: its cores and its memory in
// bytes. Zero means the inventory has not said.
func (i AgentInventory) Capacity() (cores, memoryBytes float64) {
	return inventoryNumber(i.Data, "cpuCount"), inventoryNumber(i.Data, "memoryBytes")
}

func inventoryNumber(data map[string]any, key string) float64 {
	switch value := data[key].(type) {
	// Inventory decodes with UseNumber, so a value straight off the wire is a
	// json.Number; one reloaded from a persisted document is a float64.
	case json.Number:
		parsed, err := value.Float64()
		if err != nil {
			return 0
		}
		return parsed
	case float64:
		return value
	case int:
		return float64(value)
	case int64:
		return float64(value)
	case uint64:
		return float64(value)
	}
	return 0
}

// Usage is the CPU, memory and disk of a set of hosts, as one figure each.
//
// CPU and memory are the share of all the hosts' cores and memory in use, so a
// 64-core hypervisor counts for more than a 2-core node: that is what is left
// to place work on. Disk is the mean across hosts. A host whose capacity is
// unknown is left out of CPU and memory, unless no host's is known; then they
// are the plain mean, which is the right answer for one host on its own.
//
// Every fleet figure the console shows is a Usage, so the dashboard, its chart
// and the utilization page cannot disagree about what "CPU" means.
type Usage struct {
	Hosts        int
	Cores        float64
	CoresUsed    float64
	MemoryBytes  float64
	MemUsedBytes float64
	cpu          float64
	memory       float64
	disk         float64
}

// Add counts one host's usage percentages against its capacity.
func (u *Usage) Add(cpu, memory, disk, cores, memoryBytes float64) {
	u.Hosts++
	u.Cores += cores
	u.CoresUsed += cores * cpu / 100
	u.MemoryBytes += memoryBytes
	u.MemUsedBytes += memoryBytes * memory / 100
	u.cpu += cpu
	u.memory += memory
	u.disk += disk
}

func (u Usage) CPU() float64    { return u.share(u.CoresUsed, u.Cores, u.cpu) }
func (u Usage) Memory() float64 { return u.share(u.MemUsedBytes, u.MemoryBytes, u.memory) }
func (u Usage) Disk() float64   { return u.share(0, 0, u.disk) }

func (u Usage) share(used, total, sum float64) float64 {
	if total > 0 {
		return used / total * 100
	}
	if u.Hosts == 0 {
		return 0
	}
	return sum / float64(u.Hosts)
}
