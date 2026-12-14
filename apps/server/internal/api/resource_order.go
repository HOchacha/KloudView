package api

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// resourceSortKeys are the columns the resource list sorts by. Each returns
// the value compared and whether the resource has one: a resource without a
// value sorts after every resource with one, whichever way the order runs.
var resourceSortKeys = map[string]func(domain.Resource) (sortValue, bool){
	"name": func(r domain.Resource) (sortValue, bool) {
		return sortValue{text: strings.ToLower(r.DisplayName())}, true
	},
	"type": func(r domain.Resource) (sortValue, bool) {
		return sortValue{text: string(r.Type)}, true
	},
	// Health ranks by how bad it is; unknown is not a reading and goes last.
	"health": func(r domain.Resource) (sortValue, bool) {
		rank, ok := healthRank[r.Health]
		return sortValue{number: rank}, ok
	},
	"agent": func(r domain.Resource) (sortValue, bool) {
		return sortValue{text: r.AgentID}, r.AgentID != ""
	},
	"updated": func(r domain.Resource) (sortValue, bool) {
		return sortValue{nanos: r.UpdatedAt.UnixNano()}, !r.UpdatedAt.IsZero()
	},
}

// Maintenance is a chosen quiet, ranked between healthy and warning.
var healthRank = map[domain.Health]float64{domain.HealthHealthy: 0, domain.HealthMaintenance: 0.5, domain.HealthWarning: 1, domain.HealthCritical: 2}

type sortValue struct {
	text   string
	number float64
	// nanos holds a time exactly: as a float64, nanoseconds since 1970 are
	// rounded to about 256ns, and updates that close together would tie.
	nanos int64
}

func (a sortValue) compare(b sortValue) int {
	if c := naturalCompare(a.text, b.text); c != 0 {
		return c
	}
	switch {
	case a.number < b.number:
		return -1
	case a.number > b.number:
		return 1
	}
	return cmp.Compare(a.nanos, b.nanos)
}

// naturalCompare orders text with its digit runs read as numbers, so host-2
// comes before host-10, as the console's own tables order them.
func naturalCompare(a, b string) int {
	for a != "" && b != "" {
		da, db := digitPrefix(a), digitPrefix(b)
		if da == "" || db == "" {
			if c := strings.Compare(a[:1], b[:1]); c != 0 {
				return c
			}
			a, b = a[1:], b[1:]
			continue
		}
		na, nb := strings.TrimLeft(da, "0"), strings.TrimLeft(db, "0")
		if c := cmp.Compare(len(na), len(nb)); c != 0 {
			return c
		}
		if c := strings.Compare(na, nb); c != 0 {
			return c
		}
		a, b = a[len(da):], b[len(db):]
	}
	return cmp.Compare(len(a), len(b))
}

func digitPrefix(s string) string {
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	return s[:end]
}

// resourceOrder is a parsed sort and order. The zero value keeps the store's
// order: hosts ahead of what runs on them, then by name.
type resourceOrder struct {
	key        func(domain.Resource) (sortValue, bool)
	descending bool
}

func parseResourceOrder(field, direction string) (resourceOrder, error) {
	if field == "" {
		if direction != "" {
			return resourceOrder{}, errors.New("order needs sort")
		}
		return resourceOrder{}, nil
	}
	key, ok := resourceSortKeys[field]
	if !ok {
		return resourceOrder{}, errors.New("sort must be name, type, health, agent, or updated")
	}
	switch direction {
	case "", "asc":
		return resourceOrder{key: key}, nil
	case "desc":
		return resourceOrder{key: key, descending: true}, nil
	}
	return resourceOrder{}, errors.New("order must be asc or desc")
}

// apply sorts in place. The sort is stable over the store's order, so equal
// values keep one fixed order and offset paging neither skips nor repeats.
func (o resourceOrder) apply(items []domain.Resource) {
	if o.key == nil {
		return
	}
	slices.SortStableFunc(items, func(a, b domain.Resource) int {
		va, oka := o.key(a)
		vb, okb := o.key(b)
		switch {
		case oka != okb && oka:
			return -1
		case oka != okb:
			return 1
		case !oka:
			return 0
		}
		if o.descending {
			return vb.compare(va)
		}
		return va.compare(vb)
	})
}
