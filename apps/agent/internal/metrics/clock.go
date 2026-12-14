package metrics

import "syscall"

// staUnsync is the kernel clock status bit a time daemon clears once it has
// synchronised the clock, and that the kernel sets again when the daemon
// stops steering it. timesyncd, chrony and ntpd all keep it.
const staUnsync = 0x0040

// clockReadings asks the kernel whether the clock is synchronised. A read
// with no modes set changes nothing and needs no privilege.
func clockReadings() []reading {
	var timex syscall.Timex
	if _, err := syscall.Adjtimex(&timex); err != nil {
		return nil
	}
	return timexReadings(int64(timex.Status), int64(timex.Maxerror))
}

// timexReadings is ntp_synced, 1 or 0, and ntp_maxerror_ms. maxerror is the
// kernel's bound on how far the clock may be off, not a measured offset: it
// grows while no daemon corrects the clock, so it is an upper bound.
func timexReadings(status, maxerrorMicros int64) []reading {
	synced := 1.0
	if status&staUnsync != 0 {
		synced = 0
	}
	return []reading{{"ntp_synced", synced}, {"ntp_maxerror_ms", float64(maxerrorMicros) / 1000}}
}
