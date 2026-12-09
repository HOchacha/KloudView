package store

import (
	"reflect"
	"testing"
)

func TestParseRetention(t *testing.T) {
	fallback := MetricRetention{RawDays: 30, RollupDays: 400}
	policy, err := ParseRetention(DefaultKindRetention, fallback)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]MetricRetention{"process": {14, 0}, "vm": {30, 90}, "container": {30, 90}}
	if !reflect.DeepEqual(policy.ByKind, want) {
		t.Fatalf("by kind = %v", policy.ByKind)
	}
	if policy.For("node") != fallback || policy.For("") != fallback || policy.For("process") != want["process"] {
		t.Fatal("For does not fall back to the default")
	}
	if got := policy.unrolled(); !reflect.DeepEqual(got, []string{"process"}) {
		t.Fatalf("unrolled = %v", got)
	}
	if raw, rollup := policy.longest(); raw != 30 || rollup != 400 {
		t.Fatalf("longest = %d/%d", raw, rollup)
	}
	for _, bad := range []string{"process=14", "proc=14/0", "process=0/0", "process=14/-1", "process=x/0", "vm=30/90,vm=30/90"} {
		if _, err := ParseRetention(bad, fallback); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if policy, err := ParseRetention(" node = 7 / 30 , ", fallback); err != nil || policy.For("node") != (MetricRetention{7, 30}) {
		t.Fatalf("spaces: %v %v", policy, err)
	}
}
