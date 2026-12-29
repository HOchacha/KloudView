package domain

import (
	"fmt"
	"sort"
	"time"
)

// A protection group is an operator saying three things at once: these
// services fail over together, this is how fast and how completely they must
// come back, and this is what protects their data.
//
// Everything here is written down by a person. Nothing is discovered, nothing
// is derived from an agent report, and nothing in this file decides whether a
// group is ready: a later phase judges that from the evidence the agents send,
// against the profile this group pinned.

// PrincipalKind is what an owner or a declarer is. Both are existing records,
// so a group never carries a name typed into a box that nothing can resolve.
type PrincipalKind string

const (
	PrincipalUser PrincipalKind = "user"
	PrincipalTeam PrincipalKind = "team"
)

// Valid reports whether the kind is one of the two.
func (k PrincipalKind) Valid() bool {
	switch k {
	case PrincipalUser, PrincipalTeam:
		return true
	}
	return false
}

// Principal is one user or one team.
type Principal struct {
	Kind PrincipalKind `json:"kind"`
	ID   string        `json:"id"`
}

// ProtectionSourceKind is what protects a group's data. All but the last name
// a thing an agent reports on; "other" is something an operator keeps outside
// this product, recorded so the group's cover is written down in full rather
// than looking like a gap.
//
// A kind names the shape of the evidence, not the brand. MySQL and MariaDB
// replicate by the same arrangement and are read by the same agent code, so
// they share one kind and the agent's report says which engine answered;
// likewise Percona XtraBackup and mariabackup, which write the same metadata
// files under the same names. Asking an operator to know which fork they are
// running in order to declare what protects their data would be asking them
// to get it right for the product's convenience.
type ProtectionSourceKind string

const (
	SourcePostgreSQLReplication ProtectionSourceKind = "postgresql-replication"
	SourceMySQLReplication      ProtectionSourceKind = "mysql-replication"
	SourcePgBackRest            ProtectionSourceKind = "pgbackrest"
	SourceXtraBackup            ProtectionSourceKind = "xtrabackup"
	SourceRestic                ProtectionSourceKind = "restic"
	SourceResultFile            ProtectionSourceKind = "result-file"
	SourceOther                 ProtectionSourceKind = "other"
)

// ProtectionSourceKinds are the kinds a source may carry, in the order the
// console offers them.
var ProtectionSourceKinds = []ProtectionSourceKind{
	SourcePostgreSQLReplication, SourceMySQLReplication, SourcePgBackRest,
	SourceXtraBackup, SourceRestic, SourceResultFile, SourceOther,
}

// IsReplication is whether this kind's evidence is a running copy of a
// database rather than a copy taken and set down somewhere.
//
// Everything that follows from it follows for every engine: a replica holds
// the current state of the data, so it answers a server failing and a site
// going down and it never answers a deletion, and the reading that places it
// in time is a position compared against its source's. Asking the kind rather
// than naming each engine is what lets a new engine join by writing an agent
// probe and a row in sourceDatabasePrograms.
func (k ProtectionSourceKind) IsReplication() bool {
	return k == SourcePostgreSQLReplication || k == SourceMySQLReplication
}

// Valid reports whether the kind is one this server stores.
func (k ProtectionSourceKind) Valid() bool {
	for _, kind := range ProtectionSourceKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// ReportsEvidence is whether an agent's protection report carries this kind's
// evidence. An "other" source is a statement about something outside this
// product, so no report is ever expected for it and its absence is not a gap.
func (k ProtectionSourceKind) ReportsEvidence() bool { return k != SourceOther }

// ProtectionSource is what protects which data, as an operator declares it. It
// points at the agent report that will carry its evidence by node, kind and
// name, and never at the evidence itself: the reports are written by another
// part of this system and a source whose report has not arrived yet is a
// source all the same, so a group can be filled in before an agent is updated.
type ProtectionSource struct {
	ID       string               `json:"id"`
	Kind     ProtectionSourceKind `json:"kind"`
	NodeID   string               `json:"nodeId"`
	Name     string               `json:"name"`
	Paths    []string             `json:"paths"`
	Database string               `json:"database,omitempty"`
	// RetentionDays is how long the operator expects copies to be kept. It is
	// what they committed to, not what any report found.
	RetentionDays int    `json:"retentionDays,omitempty"`
	Note          string `json:"note,omitempty"`
}

// ProtectionMember is one service in one group, and the order a recovery would
// start it in. A service is in at most one group, which is why membership is
// kept as one record per service rather than as a list on the group.
type ProtectionMember struct {
	GroupID    string `json:"groupId,omitempty"`
	NodeID     string `json:"nodeId"`
	Service    string `json:"service"`
	StartOrder int    `json:"startOrder"`
}

// ProtectionMemberKey names one service of one node, the key a membership is
// stored under. It is ServiceDecisionKey's key, so a membership and the
// operator's decision about the same service are found the same way.
func ProtectionMemberKey(nodeID, service string) string { return ServiceDecisionKey(nodeID, service) }

// ProtectionGroup is the record itself. Its members are not here; see
// ProtectionMember.
type ProtectionGroup struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// PrimarySiteID is where these services run today. RecoverySiteID is where
	// they are meant to come back, and is empty for a group whose recovery
	// site has not been chosen: a group with nowhere to go is worth writing
	// down, because that is the gap an operator most needs to see.
	PrimarySiteID  string `json:"primarySiteId"`
	RecoverySiteID string `json:"recoverySiteId,omitempty"`
	// ProfileID and ProfileVersion are the criteria this group was written
	// against. The version is pinned at creation and never moves on its own,
	// so a later version of a standard cannot quietly change what this group
	// committed to.
	ProfileID      string `json:"profileId"`
	ProfileVersion int    `json:"profileVersion"`
	Tier           string `json:"tier,omitempty"`
	// RTOMinutes and RPOMinutes are the operator's own targets. Both are
	// pointers because zero is an answer: an RPO of 0 is continuous
	// replication, and no RPO at all is a question nobody has answered.
	RTOMinutes *int `json:"rtoMinutes"`
	RPOMinutes *int `json:"rpoMinutes"`
	// CoreBusinessFunction is the operator declaring this group carries a core
	// business function. Only they can know it, and under 전자금융감독규정
	// 제23조제9항 it is what pulls the recovery time limit in.
	CoreBusinessFunction bool      `json:"coreBusinessFunction"`
	Owner                Principal `json:"owner"`
	// Declarers are who may declare a disaster for this group. The list is
	// checked at the moment somebody declares and again at the moment somebody
	// approves, not when it was written: an account taken off it, or disabled
	// since, is refused on the night.
	Declarers []Principal `json:"declarers"`
	// DependsOn names the groups this one needs to be in place before it can
	// come up: the shared base, which in practice is DNS, authentication, or
	// whatever every other group resolves a name or checks a password against.
	//
	// It is one way round on purpose. A failover of this group is refused
	// while a group it depends on is itself part way through its own failover,
	// because bringing an application up against a directory that is half
	// moved is how a recovery produces a service that answers and rejects
	// every login. Two groups that depend on each other are refused when the
	// list is saved, because there is no order that satisfies both and the
	// night of the disaster is a bad time to find that out.
	DependsOn []string           `json:"dependsOn"`
	Sources   []ProtectionSource `json:"sources"`
	Tags      map[string]string  `json:"tags,omitempty"`
	CreatedAt time.Time          `json:"createdAt"`
	UpdatedAt time.Time          `json:"updatedAt"`
}

// CriteriaFinding is one thing a group's own figures do not meet, and the
// article that says so. A finding never blocks a save: an operator recording
// what they have today is how a gap becomes visible, and refusing the record
// would only keep the gap off the screen.
//
// Message is written for whoever reads the API. The console renders its own
// sentence from Code and the figures beside it, because a sentence with a
// number in it cannot be translated as a whole.
type CriteriaFinding struct {
	Code     string           `json:"code"`
	Severity CriteriaSeverity `json:"severity"`
	Field    string           `json:"field"`
	Message  string           `json:"message"`
	// LimitMinutes is the figure the source gives, where the finding is about
	// one. The console shows it rather than restating the sentence.
	LimitMinutes *int           `json:"limitMinutes,omitempty"`
	Source       CriteriaSource `json:"source"`
}

// Finding codes. Each is one question an operator can act on.
const (
	// FindingRTORequired is a group with no recovery time where its document
	// obliges one.
	FindingRTORequired = "rto_required"
	// FindingRTOOverLimit is a recovery time looser than the source allows.
	FindingRTOOverLimit = "rto_over_limit"
	// FindingRPORequired is a group with no recovery point.
	FindingRPORequired = "rpo_required"
	// FindingRPOOverLimit is a recovery point looser than the source allows.
	FindingRPOOverLimit = "rpo_over_limit"
	// FindingRecoverySiteRequired is a group with no recovery site where its
	// document obliges a recovery centre.
	FindingRecoverySiteRequired = "recovery_site_required"
	// FindingCoreTierMismatch is a group whose core marking and tier disagree.
	FindingCoreTierMismatch = "core_tier_mismatch"
	// FindingTierRequired is a group that named no tier of a profile that has
	// them, so nothing says which figures it was written against.
	FindingTierRequired = "tier_required"
)

// ProtectionFindings is what a group does not meet, against the exact version
// of the profile it pinned. A profile that proposes no figures reports
// nothing, which is how a customer following their own policy is left alone:
// this product does not grade a policy it was not given.
//
// A finding is a requirement only where the figure it is about is written in an
// article. Where a document is silent on a figure -- 전자금융감독규정 names no
// recovery point at all -- the finding asks the operator for one and says so,
// rather than quoting an obligation that does not exist.
func ProtectionFindings(group ProtectionGroup, profile CriteriaProfile) []CriteriaFinding {
	findings := []CriteriaFinding{}
	add := func(finding CriteriaFinding) {
		if finding.Severity == "" {
			finding.Severity = profile.Severity
		}
		// An article is what makes a figure an obligation. Without one this is
		// the profile reporting a silence, which binds nobody.
		if finding.Source.Article == "" {
			finding.Severity = SeveritySuggestion
		}
		findings = append(findings, finding)
	}
	tier, hasTier := profile.Tier(group.Tier)
	if !hasTier {
		if len(profile.Tiers) > 0 {
			add(CriteriaFinding{
				Code: FindingTierRequired, Field: "tier",
				Message: fmt.Sprintf("this group names no tier of %s, so nothing says which figures it was written against", profile.Name),
				Source:  profile.TierSource,
			})
		}
		// Without a tier there are no figures to compare against, so the
		// remaining checks would compare a target with nothing.
		if profile.RTORequired && group.RTOMinutes == nil {
			add(CriteriaFinding{
				Code: FindingRTORequired, Field: "rto",
				Message: "this group has no recovery time objective",
				Source:  profile.TierSource,
			})
		}
		sort.Slice(findings, func(i, j int) bool { return findings[i].Code < findings[j].Code })
		return findings
	}
	if group.RTOMinutes == nil {
		if profile.RTORequired || tier.RTO.Minutes != nil {
			add(CriteriaFinding{
				Code: FindingRTORequired, Field: "rto",
				Message: fmt.Sprintf("this group has no recovery time objective, and %s gives %s", tier.RTO.Source.Article, tier.RTO.Text),
				Source:  tier.RTO.Source,
			})
		}
	} else if tier.RTO.MaxMinutes != nil && *group.RTOMinutes > *tier.RTO.MaxMinutes {
		add(CriteriaFinding{
			Code: FindingRTOOverLimit, Field: "rto",
			Message: fmt.Sprintf("a recovery time of %s is looser than the %s that %s gives (%s)",
				Duration(*group.RTOMinutes), Duration(*tier.RTO.MaxMinutes), tier.RTO.Source.Article, tier.RTO.Text),
			LimitMinutes: tier.RTO.MaxMinutes, Source: tier.RTO.Source,
		})
	}
	if group.RPOMinutes == nil {
		add(CriteriaFinding{
			Code: FindingRPORequired, Field: "rpo",
			Message: rpoMissingMessage(tier, profile),
			Source:  tier.RPO.Source,
		})
	} else if tier.RPO.MaxMinutes != nil && *group.RPOMinutes > *tier.RPO.MaxMinutes {
		add(CriteriaFinding{
			Code: FindingRPOOverLimit, Field: "rpo",
			Message: fmt.Sprintf("a recovery point of %s is looser than the %s that %s gives (%s)",
				Duration(*group.RPOMinutes), Duration(*tier.RPO.MaxMinutes), tier.RPO.Source.Article, tier.RPO.Text),
			LimitMinutes: tier.RPO.MaxMinutes, Source: tier.RPO.Source,
		})
	}
	if group.CoreBusinessFunction != tier.ForCoreBusiness {
		add(CriteriaFinding{
			Code: FindingCoreTierMismatch, Field: "tier",
			Message: coreMismatchMessage(group, tier),
			Source:  tier.RTO.Source,
		})
	}
	if group.RecoverySiteID == "" && profile.RecoverySiteSource.Article != "" {
		add(CriteriaFinding{
			Code: FindingRecoverySiteRequired, Field: "recoverySiteId",
			Message: fmt.Sprintf("this group has no recovery site, and %s obliges a recovery centre away from the main one", profile.RecoverySiteSource.Article),
			Source:  profile.RecoverySiteSource,
		})
	}
	sort.Slice(findings, func(i, j int) bool { return findings[i].Code < findings[j].Code })
	return findings
}

// rpoMissingMessage says why a recovery point is wanted: because the source
// names one, or because it names none and somebody still has to decide.
func rpoMissingMessage(tier CriteriaTier, profile CriteriaProfile) string {
	if tier.RPO.Minutes != nil {
		return fmt.Sprintf("this group has no recovery point objective, and %s gives %s", tier.RPO.Source.Article, tier.RPO.Text)
	}
	if tier.RPO.Source.Article == "" {
		return fmt.Sprintf("this group has no recovery point objective, and %s sets no figure for one, so it has to be your own", profile.Document)
	}
	return fmt.Sprintf("this group has no recovery point objective, and %s says %s without naming a number, so it has to be your own", tier.RPO.Source.Article, tier.RPO.Text)
}

func coreMismatchMessage(group ProtectionGroup, tier CriteriaTier) string {
	if group.CoreBusinessFunction {
		return fmt.Sprintf("this group is marked a core business function and is on the %s tier, which is not a core one", tier.Label)
	}
	return fmt.Sprintf("this group is on the %s tier, which is for a core business function, and is not marked as one", tier.Label)
}

// Duration writes a number of minutes the way the documents and an operator
// both read it. It is the API's own words; the console writes its own.
func Duration(minutes int) string {
	switch {
	case minutes == 0:
		return "0 minutes"
	case minutes%(24*60) == 0:
		return plural(minutes/(24*60), "day")
	case minutes%60 == 0:
		return plural(minutes/60, "hour")
	default:
		return plural(minutes, "minute")
	}
}

func plural(count int, unit string) string {
	if count == 1 {
		return fmt.Sprintf("1 %s", unit)
	}
	return fmt.Sprintf("%d %ss", count, unit)
}
