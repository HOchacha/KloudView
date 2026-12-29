package api

import (
	"context"
	"log/slog"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// What readiness reads about switching a group over, and how often.
//
// Both halves of it cost more than the rest of a readiness round put together,
// and for different reasons.
//
// Reading each group's recorded switches means reading its finished runs and
// then the declaration behind each of the ones that matter. Building each
// group's plan means reading the hosts' actuator declarations, their power
// controllers, the group's traffic settings, every service check in the fleet
// and every group this one depends on. A readiness round is otherwise one read
// of the fleet's evidence and then arithmetic per group, and it runs often
// enough that the verdict on the page is never stale.
//
// So these two are taken on a slower round of their own, and what the engine
// reads carries the moment it was taken. A reading nobody has taken yet is
// unknown rather than a pass: see failover_readiness.go in the domain for why
// that direction is the only safe one.

// readinessFailoverEvery is how often the switchover half is read.
//
// An hour. The things it reads change when somebody edits a group, enrols a
// host, records a controller or finishes a switch -- none of them things that
// happen on a timescale an hour misses, and all of them things a person is
// sitting in front of a screen for. An operator who has just closed a gap and
// wants to see it close can open the group's own failover plan, which reads it
// there and then.
const readinessFailoverEvery = time.Hour

// readinessFailoverRunsPerGroup is how many of a group's finished runs are read.
//
// Readiness wants two of them: the newest switch, and the newest that stood as
// a proof. Eight is enough that a run of failed attempts followed by one that
// worked still finds the one that worked, and small enough that a group
// switched over every week for a year does not make this a hundred-run read.
const readinessFailoverRunsPerGroup = 8

// failoverReadings is what the slower round produced, for every group, with the
// moment it was taken.
type failoverReadings struct {
	takenAt time.Time
	paths   map[string]domain.FailoverPathReading
	drills  map[string][]domain.FailoverDrillRecord
	// unreadable is set where the runs could not be read at all. It is one
	// flag for the fleet because one failed statement read all of them.
	unreadable bool
}

// readFailoverReadings takes the slower round for every group.
func (s *Server) readFailoverReadings(ctx context.Context, groups []domain.ProtectionGroup,
	now time.Time) failoverReadings {
	readings := failoverReadings{
		takenAt: now,
		paths:   map[string]domain.FailoverPathReading{},
		drills:  map[string][]domain.FailoverDrillRecord{},
	}
	ids := make([]string, 0, len(groups))
	for _, group := range groups {
		ids = append(ids, group.ID)
	}
	runs, err := s.groupFailoverRuns(ctx, ids)
	readings.unreadable = err != nil
	for _, group := range groups {
		if ctx.Err() != nil {
			return readings
		}
		readings.paths[group.ID] = s.readFailoverPath(ctx, group, now)
		if !readings.unreadable {
			readings.drills[group.ID] = s.failoverDrillRecords(ctx, group, runs[group.ID], now)
		}
	}
	return readings
}

// groupFailoverRuns is each group's finished runs, newest first.
func (s *Server) groupFailoverRuns(ctx context.Context, groupIDs []string) (map[string][]domain.RunbookRun, error) {
	if s.runs == nil || len(groupIDs) == 0 {
		return map[string][]domain.RunbookRun{}, nil
	}
	runs, err := s.runs.GroupRuns(ctx, groupIDs, readinessFailoverRunsPerGroup)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("the fleet's switchover records could not be read", "error", err)
		}
		return nil, err
	}
	return runs, nil
}

// failoverDrillRecords turns one group's runs into what readiness reads, by
// building each one's failover record. The record is the one place that works
// out where the clock started and stopped and how each server was settled, and
// a second answer to either would be a second answer an examiner could put
// beside the first.
func (s *Server) failoverDrillRecords(ctx context.Context, group domain.ProtectionGroup,
	runs []domain.RunbookRun, now time.Time) []domain.FailoverDrillRecord {
	records := make([]domain.FailoverDrillRecord, 0, len(runs))
	profile, profileKnown := domain.Profile(group.ProfileID, group.ProfileVersion)
	for _, run := range runs {
		if !domain.RunFinished(run.Status) {
			continue
		}
		input := domain.RecordInput{
			Run: run, Group: group, Kind: failoverKindOf(run), NodeNames: map[string]string{},
			Profile: profile, ProfileKnown: profileKnown, Now: now,
		}
		for _, node := range run.TargetIDs {
			if resource, ok := s.store.Resource(node); ok {
				input.NodeNames[node] = resource.DisplayName()
			}
		}
		if s.declarations != nil && run.DeclarationID != "" {
			if declaration, ok, err := s.declarations.Declaration(ctx, run.DeclarationID); err == nil && ok {
				input.Declaration = &declaration
			} else if err != nil && ctx.Err() == nil {
				// The record then carries no declaration, so it has no start
				// for the clock and measures no recovery time. That reads as a
				// switch with nothing known about its timing, which is what it
				// is, rather than as one that was quick.
				slog.Warn("a switchover's declaration could not be read",
					"runId", run.ID, "declarationId", run.DeclarationID, "error", err)
			}
		}
		records = append(records, domain.FailoverDrillFrom(domain.BuildFailoverRecord(input)))
	}
	return domain.LinkFailoverWayBack(records)
}

// readFailoverPath builds one group's plan and reads the gaps off it.
//
// The kind is a failover rather than a planned switch or a failback, because
// the question this answers is whether this group could be recovered if its
// primary side were gone, which is the failover. A planned switch of the same
// group needs everything the failover needs and more.
func (s *Server) readFailoverPath(ctx context.Context, group domain.ProtectionGroup,
	now time.Time) domain.FailoverPathReading {
	facts := s.readGroupFacts(ctx, group, now)
	plan := domain.BuildFailoverPlan(s.planInput(ctx, facts, domain.PlanFailover))
	if ctx.Err() != nil {
		return domain.FailoverPathReading{TakenAt: now,
			Unreadable: "this server was shutting down while the plan was being read"}
	}
	return domain.ReadFailoverPath(plan, now)
}
