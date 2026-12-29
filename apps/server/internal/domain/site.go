package domain

import "time"

// SiteRole is what a site does when a service has to be recovered somewhere
// else. It decides nothing on its own; it is what an operator reads before
// choosing where a node's services come back.
type SiteRole string

const (
	// SitePrimary is where the services run today.
	SitePrimary SiteRole = "primary"
	// SiteSecondary is where they are meant to come back.
	SiteSecondary SiteRole = "secondary"
	// SiteWitness holds no services of its own and is there to break a tie.
	SiteWitness SiteRole = "witness"
)

// Valid reports whether the role is one of the three. An empty role is not
// valid to write; see EffectiveRole for what an already stored one means.
func (r SiteRole) Valid() bool {
	switch r {
	case SitePrimary, SiteSecondary, SiteWitness:
		return true
	}
	return false
}

// Site is a place nodes run in. It is flat and never auto-populates: a site is
// written down by an operator, so it says where recovery would go, which no
// selector over tags can answer.
type Site struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Role        SiteRole          `json:"role"`
	Description string            `json:"description,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
	CreatedAt   time.Time         `json:"createdAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
}

// EffectiveRole is the role of a site stored before roles existed, which
// carries none: it is where services run today, because that is the only site
// anyone had. A site a recovery may move services to is one somebody marked
// secondary, so nothing here ever claims a site can take over.
func (s Site) EffectiveRole() SiteRole {
	if s.Role == "" {
		return SitePrimary
	}
	return s.Role
}
