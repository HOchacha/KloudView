package domain

import (
	"regexp"
	"strings"
)

// MetricUnit is what a reading counts, and so what a threshold on it is
// written in.
type MetricUnit string

const (
	UnitPercent MetricUnit = "percent"
	UnitCount   MetricUnit = "count"
	UnitRate    MetricUnit = "rate" // bytes per second
	UnitBool    MetricUnit = "bool" // 1 or 0
	UnitMs      MetricUnit = "ms"
)

// unitCeiling is the largest value a unit can take. A threshold above it can
// never be crossed, so a rule carrying one is a mistake.
var unitCeiling = map[MetricUnit]float64{UnitPercent: 100, UnitBool: 1}

// Ceiling is the largest value a reading in this unit can take, if it has one.
func (u MetricUnit) Ceiling() (float64, bool) {
	ceiling, ok := unitCeiling[u]
	return ceiling, ok
}

// MetricReading is one entry of what an alert rule may be written against.
// A family stands for one reading per mount, disk or NIC: Name is its prefix
// and the agent appends the instance, as in fs_root or link_eth0.
type MetricReading struct {
	Name   string     `json:"name"`
	Family bool       `json:"family,omitempty"`
	Unit   MetricUnit `json:"unit"`
	Label  string     `json:"label"`
	Hint   string     `json:"hint"`
	// Source is ReadingFromLogs for a count the server sums from the node's
	// log reports over the rule's duration, and empty for a reading a metric
	// sample carries.
	Source string `json:"source,omitempty"`
	// Cumulative marks a counter that only rises until its source restarts,
	// so a rule may ask whether it rose since the previous sample.
	Cumulative bool `json:"cumulative,omitempty"`
}

// OperatorIncreased compares how much a cumulative reading rose since the
// previous sample with the threshold, rather than the reading itself.
const OperatorIncreased = "increased"

// ReadingFromLogs marks a reading counted from log reports. No sample carries
// it, so it is outside the agent's 64-value cap, and a rule on it fires as
// soon as the count over its duration crosses the threshold.
const ReadingFromLogs = "logs"

// LogCountHint is the hint of every per-priority log count.
const LogCountHint = "Entries the node's own journal logged at this priority within the rule's duration. Container output is not counted. Counts are kept by the minute, so a count can reach up to a minute further back than the duration."

// MetricCatalog is every reading a rule may name. Validation, the rule form
// and docs/api.md all read this table.
var MetricCatalog = []MetricReading{
	{Name: "cpu", Unit: UnitPercent, Label: "CPU", Hint: "Share of all cores, averaged over the sample."},
	{Name: "memory", Unit: UnitPercent, Label: "Memory", Hint: "Share of installed memory in use."},
	{Name: "disk", Unit: UnitPercent, Label: "Disk", Hint: "Share of the root filesystem in use."},
	{Name: "network_rx_rate", Unit: UnitRate, Label: "Network (RX rate)", Hint: "Inbound throughput on the node's physical NICs."},
	{Name: "network_tx_rate", Unit: UnitRate, Label: "Network (TX rate)", Hint: "Outbound throughput on the node's physical NICs."},
	{Name: "swap", Unit: UnitPercent, Label: "Swap", Hint: "Share of swap in use. A host without swap reports nothing."},
	{Name: "cpu_iowait", Unit: UnitPercent, Label: "CPU iowait", Hint: "Share of CPU time spent waiting on disk I/O."},
	{Name: "fs_max", Unit: UnitPercent, Label: "Fullest filesystem", Hint: "The fullest local mount, so one rule covers every mount on the node."},
	{Name: "inode_max", Unit: UnitPercent, Label: "Fullest inode table", Hint: "Inodes used on the local mount that has used the most."},
	{Name: "disk_util_max", Unit: UnitPercent, Label: "Busiest disk", Hint: "Share of time the busiest physical disk was busy."},
	{Name: "nfs_stalled", Unit: UnitCount, Label: "NFS mounts not responding", Hint: "NFS mounts that did not answer within 2 seconds."},
	{Name: "link_down", Unit: UnitCount, Label: "NICs without link", Hint: "Physical NICs that have no carrier."},
	{Name: "ntp_synced", Unit: UnitBool, Label: "Clock synchronized", Hint: "1 while the kernel clock is synchronized, 0 when it is not. Fire on below 1."},
	{Name: "ntp_maxerror_ms", Unit: UnitMs, Label: "Clock error bound (ms)", Hint: "The kernel's upper bound on clock error, not the error itself."},
	// Counters since the container started, not shares.
	{Name: "oom_kills", Unit: UnitCount, Label: "OOM kills", Hint: "Times the kernel killed something in this container since it started. Rose by more than 0 means it happened again.", Cumulative: true},
	{Name: "throttled_usec", Unit: UnitCount, Label: "CPU throttled (µs)", Hint: "Microseconds the kernel held this container off the CPU for exceeding its quota.", Cumulative: true},
	{Name: "throttled_count", Unit: UnitCount, Label: "CPU throttled (periods)", Hint: "Periods in which this container was held off the CPU.", Cumulative: true},
	// Counts from the node's log reports, summed over the rule's duration.
	{Name: "log_emerg", Unit: UnitCount, Label: "Journal: emergency", Hint: LogCountHint, Source: ReadingFromLogs},
	{Name: "log_alert", Unit: UnitCount, Label: "Journal: alert", Hint: LogCountHint, Source: ReadingFromLogs},
	{Name: "log_crit", Unit: UnitCount, Label: "Journal: critical", Hint: LogCountHint, Source: ReadingFromLogs},
	{Name: "log_err", Unit: UnitCount, Label: "Journal: error", Hint: LogCountHint, Source: ReadingFromLogs},
	{Name: "log_warning", Unit: UnitCount, Label: "Journal: warning", Hint: LogCountHint, Source: ReadingFromLogs},
	{Name: "log_notice", Unit: UnitCount, Label: "Journal: notice", Hint: LogCountHint, Source: ReadingFromLogs},
	{Name: "log_info", Unit: UnitCount, Label: "Journal: info", Hint: LogCountHint, Source: ReadingFromLogs},
	{Name: "log_debug", Unit: UnitCount, Label: "Journal: debug", Hint: LogCountHint, Source: ReadingFromLogs},
	{Name: "log_auth_failures", Unit: UnitCount, Label: "Failed logins", Hint: "Failed SSH passwords and failed sudo, su and login authentications within the rule's duration, read from the lines the node streams. Any local user can write such a line with logger, so a count is a lead, not proof. Lines the agent's rate cap dropped are not counted. Counts are kept by the minute, so a count can reach up to a minute further back than the duration.", Source: ReadingFromLogs},
	{Name: "log_kernel_io_errors", Unit: UnitCount, Label: "Kernel I/O errors", Hint: "Kernel lines reporting an I/O error within the rule's duration. Counts are kept by the minute, so a count can reach up to a minute further back than the duration.", Source: ReadingFromLogs},
	{Name: "fs_", Family: true, Unit: UnitPercent, Label: "Filesystem used, per mount", Hint: "Share of one mount in use. / is fs_root and /var/lib/mysql is fs_var_lib_mysql."},
	{Name: "inode_", Family: true, Unit: UnitPercent, Label: "Inodes used, per mount", Hint: "Share of one mount's inodes in use, named like fs_."},
	{Name: "nfs_", Family: true, Unit: UnitPercent, Label: "NFS used, per mount", Hint: "Share of one NFS mount in use, named like fs_."},
	{Name: "disk_util_", Family: true, Unit: UnitPercent, Label: "Disk busy, per disk", Hint: "Share of time one physical disk was busy, such as disk_util_sda."},
	{Name: "link_", Family: true, Unit: UnitBool, Label: "NIC link, per NIC", Hint: "1 while the NIC has carrier, 0 when it does not, such as link_eth0."},
	{Name: "link_speed_", Family: true, Unit: UnitRate, Label: "Link speed, per NIC", Hint: "One physical NIC's negotiated link speed in bytes per second, such as link_speed_eth0. 1 Gb/s reads as 125000000. No reading while the NIC has no carrier or its driver reports no speed."},
	{Name: "net_util_", Family: true, Unit: UnitPercent, Label: "Link utilization, per NIC", Hint: "The busier direction's share of one physical NIC's link speed, such as net_util_eth0. Receive and transmit are not added: a full-duplex link carries each at its full speed, so adding them would read a half-loaded port as saturated. No reading while the NIC has no carrier or its driver reports no speed."},
	{Name: "nic_errors_", Family: true, Unit: UnitCount, Label: "NIC errors, per NIC", Hint: "Errors per second since the previous sample. Over 0 means they are rising."},
	{Name: "nic_drops_", Family: true, Unit: UnitCount, Label: "NIC drops, per NIC", Hint: "Dropped packets per second since the previous sample. Over 0 means they are rising."},
	{Name: "nic_crc_", Family: true, Unit: UnitCount, Label: "NIC CRC errors, per NIC", Hint: "Received frames with a bad checksum per second since the previous sample, a sign of a bad cable or port. Over 0 means they are rising."},
	{Name: "net_rx_", Family: true, Unit: UnitRate, Label: "Inbound throughput, per NIC", Hint: "Inbound throughput on one physical NIC, such as net_rx_eth0."},
	{Name: "ping_loss_", Family: true, Unit: UnitPercent, Label: "Ping loss, per target", Hint: "Share of 5 ICMP echoes that got no reply, sent every minute to the rule's probe target, such as ping_loss_core1. A target that answers nothing reads 100. No reading while the node refuses the agent ICMP."},
	{Name: "ping_rtt_", Family: true, Unit: UnitMs, Label: "Ping round trip, per target", Hint: "Mean reply time of the echoes that came back, in milliseconds, such as ping_rtt_core1. No reading when none came back."},
	{Name: "net_tx_", Family: true, Unit: UnitRate, Label: "Outbound throughput, per NIC", Hint: "Outbound throughput on one physical NIC, such as net_tx_eth0."},
}

// ReadingNameMaxLength and readingNamePattern bound a named reading as the
// ingest path accepts it, so a rule cannot name a reading no sample can carry.
const ReadingNameMaxLength = 48

var readingNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// ValidReadingName reports whether a sample may carry a reading by this name.
func ValidReadingName(name string) bool {
	return len(name) <= ReadingNameMaxLength && readingNamePattern.MatchString(name)
}

// LookupMetric finds the catalog entry for a name a rule is written against.
// A fixed name wins over a family it also starts with: link_down is a count,
// not the link of a NIC called "down". Among families the longest prefix wins:
// link_speed_eth0 is a speed in bytes per second, not the carrier of a NIC
// called "speed_eth0", whichever order the catalog happens to list the two in.
func LookupMetric(name string) (MetricReading, bool) {
	if !ValidReadingName(name) {
		return MetricReading{}, false
	}
	for _, reading := range MetricCatalog {
		if !reading.Family && reading.Name == name {
			return reading, true
		}
	}
	// A family's own name names no reading: the agent always appends the mount,
	// disk or NIC. Without this, link_speed_ would read as the carrier of a NIC
	// called "speed_" and a rule on it would wait forever.
	for _, reading := range MetricCatalog {
		if reading.Family && reading.Name == name {
			return MetricReading{}, false
		}
	}
	best, found := MetricReading{}, false
	for _, reading := range MetricCatalog {
		if !reading.Family || len(name) <= len(reading.Name) || !strings.HasPrefix(name, reading.Name) {
			continue
		}
		if !found || len(reading.Name) > len(best.Name) {
			best, found = reading, true
		}
	}
	return best, found
}
