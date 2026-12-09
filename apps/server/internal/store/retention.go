package store

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// MetricRetention is how long one kind of resource keeps its metrics: raw
// samples for RawDays, then one-minute rollups for RollupDays. A RollupDays
// of zero means the kind is never rolled up, so its history ends with its
// raw samples.
type MetricRetention struct {
	RawDays    int
	RollupDays int
}

// RetentionPolicy gives each resource kind its own retention and every other
// kind, unknown ones and rows written before kinds were recorded included,
// the default. A row keeps the kind it was written with, so a resource that
// is deleted keeps the retention it had.
type RetentionPolicy struct {
	Default MetricRetention
	ByKind  map[string]MetricRetention
}

// DefaultKindRetention is what the server keeps per kind unless
// KLOUDVIEW_METRIC_RETENTION says otherwise. Processes come and go by the
// thousand and are what a fleet's metric tables are mostly made of; their
// history is for the last incident, not for next year. Hosts keep the
// default.
const DefaultKindRetention = "process=14/0,vm=30/90,container=30/90"

// For returns the retention of a kind.
func (p RetentionPolicy) For(kind string) MetricRetention {
	if retention, ok := p.ByKind[kind]; ok {
		return retention
	}
	return p.Default
}

// Kinds lists the kinds with their own retention, sorted.
func (p RetentionPolicy) Kinds() []string {
	kinds := make([]string, 0, len(p.ByKind))
	for kind := range p.ByKind {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	return kinds
}

// unrolled lists the kinds that are never rolled up.
func (p RetentionPolicy) unrolled() []string {
	kinds := []string{}
	for _, kind := range p.Kinds() {
		if p.ByKind[kind].RollupDays == 0 {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

// longest returns the most days any kind keeps raw samples and rollups.
func (p RetentionPolicy) longest() (raw, rollup int) {
	raw, rollup = p.Default.RawDays, p.Default.RollupDays
	for _, retention := range p.ByKind {
		raw = max(raw, retention.RawDays)
		rollup = max(rollup, retention.RollupDays)
	}
	return raw, rollup
}

// ParseRetention reads "kind=raw/rollup,..." in days, for example
// "process=14/0,vm=30/90". Each kind must be a resource type, raw days at
// least 1, and rollup days zero (no rollup) or more.
func ParseRetention(spec string, fallback MetricRetention) (RetentionPolicy, error) {
	policy := RetentionPolicy{Default: fallback, ByKind: map[string]MetricRetention{}}
	known := map[string]bool{}
	for _, kind := range []domain.ResourceType{domain.ResourceNode, domain.ResourceHypervisor, domain.ResourceVM, domain.ResourceContainer, domain.ResourceProcess} {
		known[string(kind)] = true
	}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kind, days, ok := strings.Cut(part, "=")
		kind = strings.TrimSpace(kind)
		raw, rollup, ok2 := strings.Cut(days, "/")
		if !ok || !ok2 {
			return RetentionPolicy{}, fmt.Errorf("metric retention %q: want kind=raw/rollup in days", part)
		}
		if !known[kind] {
			return RetentionPolicy{}, fmt.Errorf("metric retention %q: %q is not a resource type", part, kind)
		}
		if _, dup := policy.ByKind[kind]; dup {
			return RetentionPolicy{}, fmt.Errorf("metric retention: %q is given twice", kind)
		}
		rawDays, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || rawDays < 1 {
			return RetentionPolicy{}, fmt.Errorf("metric retention %q: raw days must be a whole number of at least 1", part)
		}
		rollupDays, err := strconv.Atoi(strings.TrimSpace(rollup))
		if err != nil || rollupDays < 0 {
			return RetentionPolicy{}, fmt.Errorf("metric retention %q: rollup days must be 0 (none) or more", part)
		}
		policy.ByKind[kind] = MetricRetention{RawDays: rawDays, RollupDays: rollupDays}
	}
	return policy, nil
}
