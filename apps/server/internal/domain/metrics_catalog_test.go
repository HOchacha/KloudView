package domain

import "testing"

// A reading's unit decides what a threshold on it means, so a name two
// families both prefix has to resolve to the longer one. link_ is listed
// first, and matching on the first prefix made link_speed_eth0 a carrier bool:
// a speed in bytes per second read as a 1-or-0, and a rule on it was refused
// for exceeding the bool ceiling.
func TestTheLongestFamilyPrefixWins(t *testing.T) {
	for name, want := range map[string]struct {
		family string
		unit   MetricUnit
	}{
		"link_speed_eth0": {"link_speed_", UnitRate},
		"link_eth0":       {"link_", UnitBool},
		"net_util_eth0":   {"net_util_", UnitPercent},
		"net_rx_eth0":     {"net_rx_", UnitRate},
		"fs_var_lib":      {"fs_", UnitPercent},
	} {
		reading, ok := LookupMetric(name)
		if !ok {
			t.Errorf("%s is in no family", name)
			continue
		}
		if reading.Name != want.family || reading.Unit != want.unit {
			t.Errorf("%s = %s in %s, want %s in %s", name, reading.Name, reading.Unit, want.family, want.unit)
		}
	}

	// A fixed name still beats every family, however long the prefix.
	if reading, _ := LookupMetric("link_down"); reading.Name != "link_down" || reading.Unit != UnitCount {
		t.Errorf("link_down = %+v, want the fixed count", reading)
	}
	// A family's own name is not a reading, and neither is a name no family
	// prefixes.
	for _, name := range []string{"link_speed_", "net_util_", "net_util", "nope_eth0"} {
		if reading, ok := LookupMetric(name); ok {
			t.Errorf("%s resolved to %+v", name, reading)
		}
	}
}

// Utilisation is a share of the link, so a rule may not ask for more than all
// of it; a speed is a rate, which has no ceiling.
func TestLinkUtilisationIsAShareAndLinkSpeedIsNot(t *testing.T) {
	util, _ := LookupMetric("net_util_eth0")
	if ceiling, ok := util.Unit.Ceiling(); !ok || ceiling != 100 {
		t.Errorf("net_util_eth0 ceiling = %v/%v, want 100", ceiling, ok)
	}
	speed, _ := LookupMetric("link_speed_eth0")
	if _, ok := speed.Unit.Ceiling(); ok {
		t.Error("link_speed_eth0 has a ceiling; a rate has none")
	}
}
