package domain

import (
	"strings"
	"testing"
)

// A log count is kept by the minute, so a rule can count up to a minute more
// than its duration. Every log reading's hint says so.
func TestEveryLogReadingSaysItCountsByTheMinute(t *testing.T) {
	for _, reading := range MetricCatalog {
		if reading.Source == ReadingFromLogs && !strings.Contains(reading.Hint, "kept by the minute") {
			t.Errorf("%s: hint %q does not say counts are kept by the minute", reading.Name, reading.Hint)
		}
	}
}
