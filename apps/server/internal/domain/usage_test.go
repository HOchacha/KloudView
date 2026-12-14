package domain

import (
	"encoding/json"
	"testing"
)

// Inventory decodes with UseNumber, so hardware figures arrive as json.Number.
// Reading only float64 silently reported every node as having no capacity,
// which zeroes core counts and hides the capacity summary.
func TestCapacityReadsEveryNumericShape(t *testing.T) {
	for name, data := range map[string]map[string]any{
		"json.Number": {"cpuCount": json.Number("24")},
		"float64":     {"cpuCount": float64(24)},
		"int":         {"cpuCount": 24},
		"int64":       {"cpuCount": int64(24)},
		"uint64":      {"cpuCount": uint64(24)},
	} {
		if cores, _ := (AgentInventory{Data: data}).Capacity(); cores != 24 {
			t.Errorf("%s: cores = %v, want 24", name, cores)
		}
	}
	for name, data := range map[string]map[string]any{
		"missing key": {},
		"nil map":     nil,
		"unparseable": {"cpuCount": json.Number("not-a-number")},
		"wrong type":  {"cpuCount": "24"},
	} {
		if cores, _ := (AgentInventory{Data: data}).Capacity(); cores != 0 {
			t.Errorf("%s: cores = %v, want 0", name, cores)
		}
	}
}
