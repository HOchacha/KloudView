package actuator

import "testing"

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
