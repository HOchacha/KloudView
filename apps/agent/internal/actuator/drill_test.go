package actuator

import (
	"slices"
	"testing"
)

// A record read back from disk has no seconds map at all: an empty map is
// written out as nothing and read back as nil. Everything that times a stage
// has to survive that, because the path that reads a record back is the one
// that cleans up after a killed process, and a crash there leaves a copy of
// real customer data on a host.
func TestARecordWithNoTimesStillTakesOne(t *testing.T) {
	record := DrillRecord{Name: "ledger"}
	if record.Seconds != nil {
		t.Fatal("this test is about a record whose map is nil")
	}
	record.Measure(DrillStageCleanup, 1.5)
	if record.Seconds[DrillStageCleanup] != 1.5 {
		t.Fatalf("the cleanup stage reads %v, expected 1.5", record.Seconds[DrillStageCleanup])
	}
	record.Measure("total", 2)
	if len(record.Seconds) != 2 {
		t.Fatalf("the record holds %d times, expected 2", len(record.Seconds))
	}
}

// Nothing a drill runs may dump core, and every unit it runs in says so.
//
// This test is here because it happened: stopping a restored cluster sends
// SIGQUIT, which is a crash as far as the kernel is concerned, and on this host
// -- Ubuntu, whose core_pattern pipes to apport -- it left a 2.3 MB report of a
// drill process's memory in /var/crash. The clean-up read the drill directory
// back and correctly reported it empty. The bank's restored data was outside
// it, in a file nothing in this product looks at.
func TestNothingADrillRunsMayDumpCore(t *testing.T) {
	properties := drillUnitProperties(&DeclaredDrillLimits{CPUPercent: 50, IOWeight: 50, MemoryMaxBytes: 1 << 30})
	for _, wanted := range []string{
		"--property=LimitCORE=0",
		"--property=CPUQuota=50%",
		"--property=IOWeight=50",
		"--property=MemoryMax=1073741824",
		"--property=TasksMax=512",
	} {
		if !slices.Contains(properties, wanted) {
			t.Errorf("a drill unit is started without %s: %v", wanted, properties)
		}
	}
}
