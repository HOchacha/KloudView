package api

import (
	"context"
	"log/slog"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// EvaluateReadiness judges every protection group, on start and then on every
// pass, and takes the day's DR sheet once the site-zone date has none.
//
// Every group is judged on every pass, not only the ones whose evidence has
// arrived since the last one. The verdict carries the moment it was judged, and
// a verdict dated an hour ago is a verdict a reader cannot tell from one nobody
// is keeping up to date; a pass is O(members) per group with one read of the
// fleet's evidence in front of it, so there is nothing to save by skipping the
// quiet groups.
func (s *Server) EvaluateReadiness(ctx context.Context, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		s.evaluateReadinessOnce(ctx, time.Now().UTC())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// evaluateReadinessOnce judges every group from one reading of the fleet.
//
// It never calls ResourceScopes. Each call scans every membership and relation,
// which on a fleet of tens of thousands of resources is the most expensive thing
// a group write does, and a job on a one-minute tick would pay it over and over
// for nothing: the stored verdict is the real one, judged over the whole group,
// and scope decides only what a reader is shown. Scopes are resolved once per
// API request, where the group list already resolves them.
func (s *Server) evaluateReadinessOnce(ctx context.Context, now time.Time) {
	groups := s.store.ListProtectionGroups()
	if len(groups) > 0 {
		fleet := s.readinessFleet(ctx, now)
		// The answers this pass is replacing, read once for the whole fleet.
		// The stability rule is the only thing that wants them: a missed
		// recovery point is withdrawn when the point has come back inside the
		// objective by more than a margin, and nothing else here looks back.
		previous := s.storedReadiness(ctx, groups)
		// Every group's restore drills, read once for the whole fleet, as the
		// previous answers are. A read per group would be a read per group on
		// every tick.
		drills, unreadable := s.groupDrills(ctx, groups)
		// Which groups are being switched over by a drill right now. A drill
		// moves a group's evidence for real, so this job raises a real alert
		// about it, and the alert has to say which it is.
		liveDrills := s.groupsUnderADrill(ctx, groups)
		// And the switchover half, on its own slower round: see
		// failover_readiness.go for what it costs and why an hour.
		if now.Sub(s.failoverReadAt) >= readinessFailoverEvery {
			s.failoverReadings = s.readFailoverReadings(ctx, groups, now)
			s.failoverReadAt = now
		}
		for _, group := range groups {
			if ctx.Err() != nil {
				return
			}
			s.evaluateGroupReadiness(ctx, group, fleet, previous[group.ID],
				drills[group.ID], unreadable, liveDrills[group.ID], now)
		}
	}
	s.takeDRSheetIfDue(ctx, now)
}

// evaluateGroupReadiness judges one group, stores the verdict, and tells
// whoever is on call if it moved.
func (s *Server) evaluateGroupReadiness(ctx context.Context, group domain.ProtectionGroup,
	fleet readinessFleet, previous *domain.GroupReadiness,
	drills []domain.DrillRecord, drillsUnreadable, underADrill bool, now time.Time) {
	members := s.store.ProtectionMembers(group.ID)
	input := s.readinessInput(group, members, fleet, previous, now)
	input.Drills, input.DrillsUnreadable = drills, drillsUnreadable
	// The switchover half, from the last slower round. A group added since
	// that round has no reading, and the engine reads that as a question not
	// yet asked rather than as one that passed.
	if reading, taken := s.failoverReadings.paths[group.ID]; taken {
		input.FailoverPath = &reading
	}
	input.FailoverDrills = s.failoverReadings.drills[group.ID]
	input.FailoverDrillsUnreadable = s.failoverReadings.unreadable
	input.FailoverDrillsReadAt = s.failoverReadings.takenAt
	judged := domain.EvaluateReadiness(input)
	saved, err := s.readiness.SaveGroupReadiness(ctx, judged)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("a group's recovery verdict could not be stored", "groupId", group.ID, "error", err)
		}
		return
	}
	s.readinessAlert(group, members, saved, underADrill, now)
}

// groupsUnderADrill is every group with a live declaration marked as a drill.
//
// A read that fails is no drills rather than a pass skipped: the only thing it
// changes is a word in an alert's title, and a missing word is better than a
// drill marking on a real disaster.
func (s *Server) groupsUnderADrill(ctx context.Context, groups []domain.ProtectionGroup) map[string]bool {
	under := map[string]bool{}
	if s.declarations == nil {
		return under
	}
	for _, group := range groups {
		if ctx.Err() != nil {
			return under
		}
		declaration, live, err := s.declarations.LiveDeclaration(ctx, group.ID)
		if err != nil || !live {
			continue
		}
		under[group.ID] = declaration.Drill
	}
	return under
}

// storedReadiness is each group's last answer, by group id. A group nothing has
// judged is absent, and the engine reads that as a group whose evidence it has
// nothing to hold against: the stability rule holds nothing over from an answer
// that does not exist.
//
// A read that fails is no answers at all rather than a pass skipped. The rule it
// feeds only ever holds a missed objective open, so losing it reports the
// evidence in front of the job, which is the safe direction.
func (s *Server) storedReadiness(ctx context.Context, groups []domain.ProtectionGroup) map[string]*domain.GroupReadiness {
	previous := map[string]*domain.GroupReadiness{}
	ids := make([]string, 0, len(groups))
	for _, group := range groups {
		ids = append(ids, group.ID)
	}
	rows, err := s.readiness.GroupReadinessRows(ctx, ids)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("the fleet's stored recovery verdicts could not be read", "error", err)
		}
		return previous
	}
	for index := range rows {
		previous[rows[index].GroupID] = &rows[index]
	}
	return previous
}

// readinessFleet is everything the engine reads about the fleet, gathered once
// for the whole pass: each node, what runs on it, and its recovery evidence.
type readinessFleet struct {
	nodes    map[string]domain.ReadinessNode
	evidence map[string]domain.ReadinessNodeEvidence
	// services is what each service is, by ProtectionMemberKey, as the engine
	// asks for it.
	services map[string]domain.NodeService
}

// readinessFleet reads the fleet once: the node list, every node's protection
// report in one query, each node's inventory, and the fleet's service decisions
// once rather than once per node.
func (s *Server) readinessFleet(ctx context.Context, now time.Time) readinessFleet {
	fleet := readinessFleet{
		nodes:    map[string]domain.ReadinessNode{},
		evidence: map[string]domain.ReadinessNodeEvidence{},
		services: map[string]domain.NodeService{},
	}
	resources := []domain.Resource{}
	ids := []string{}
	for _, resource := range s.store.ListResources() {
		if holdsProtection(resource) {
			resources = append(resources, resource)
			ids = append(ids, resource.ID)
		}
	}
	reports := map[string]domain.StoredProtectionReport{}
	if found, err := s.protection.ProtectionReports(ctx, ids); err != nil {
		// Every node then reads as one whose report could not be read, which is
		// unknown and never ready. A verdict skipped would be a verdict nobody
		// could tell from a good one.
		if ctx.Err() == nil {
			slog.Error("the fleet's recovery evidence could not be read", "error", err)
		}
	} else {
		for _, report := range found {
			reports[report.NodeID] = report
		}
	}
	nodeSites := s.store.NodeSites()
	siteNames := map[string]string{}
	for _, site := range s.store.ListSites() {
		siteNames[site.ID] = site.Name
	}
	decisions := s.store.ServiceDecisionsByNode()
	online := s.onlineAgentIDs(now)
	for _, resource := range resources {
		report, services := s.nodeServicesWith(resource, now, decisions)
		siteID := nodeSites[resource.ID]
		fleet.nodes[resource.ID] = domain.ReadinessNode{
			ID: resource.ID, Name: resource.DisplayName(),
			SiteID: siteID, SiteName: siteNames[siteID],
			// Only an ok report says what runs on this node now. A stale list,
			// no list, or an agent that does not discover services leaves every
			// question about its members unanswerable rather than answered.
			ServicesReadable: report.status == serviceStatusOK,
		}
		for _, service := range services {
			fleet.services[domain.ProtectionMemberKey(resource.ID, service.Name)] = service
		}
		node := domain.ReadinessNodeEvidence{Status: protectionStatusNotReported, Online: online[resource.AgentID]}
		if s.agentReadsProtection(resource.AgentID) {
			node.Status = protectionStatusAwaiting
		}
		if stored, found := reports[resource.ID]; found {
			node.Status = protectionStatusOK
			node.Report = &stored
		}
		fleet.evidence[resource.ID] = node
	}
	return fleet
}

// readinessInput is one group's evidence, taken from the fleet's. Only the
// nodes this group names travel, so a finding can never be about a node the
// group does not hold.
func (s *Server) readinessInput(group domain.ProtectionGroup, members []domain.ProtectionMember,
	fleet readinessFleet, previous *domain.GroupReadiness, now time.Time) domain.ReadinessInput {
	profile, known := domain.Profile(group.ProfileID, group.ProfileVersion)
	input := domain.ReadinessInput{
		Group: group, Members: members, Profile: profile, ProfileKnown: known,
		Previous: previous,
		Services: map[string]domain.NodeService{},
		Nodes:    map[string]domain.ReadinessNode{},
		Evidence: map[string]domain.ReadinessNodeEvidence{},
		Now:      now,
	}
	named := []string{}
	for _, member := range members {
		named = append(named, member.NodeID)
	}
	for _, source := range group.Sources {
		named = append(named, source.NodeID)
	}
	for _, nodeID := range named {
		if node, ok := fleet.nodes[nodeID]; ok {
			input.Nodes[nodeID] = node
		}
		if evidence, ok := fleet.evidence[nodeID]; ok {
			input.Evidence[nodeID] = evidence
		}
	}
	for _, member := range members {
		key := domain.ProtectionMemberKey(member.NodeID, member.Service)
		if service, ok := fleet.services[key]; ok {
			input.Services[key] = service
		}
	}
	return input
}

// drSheetDate is the day a snapshot taken now belongs to: the plain calendar
// date in the site's zone. A sheet is a snapshot and not a period, so it is not
// the inspection day, whose boundary is 09:00 because a judgement sheet covers
// the hours between two of them.
func (s *Server) drSheetDate(now time.Time) string {
	return now.In(s.siteLocation()).Format("2006-01-02")
}

// takeDRSheetIfDue takes today's snapshot when the day has none, or has one
// that failed. A day absent from the list reads as a day nothing was wrong on,
// so a day that could not be taken is recorded as a failure with its reason.
func (s *Server) takeDRSheetIfDue(ctx context.Context, now time.Time) {
	if s.drSheets == nil {
		return
	}
	date := s.drSheetDate(now)
	stored, found, err := s.drSheets.DRSheet(ctx, date)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("the day's DR sheet could not be read", "date", date, "error", err)
		}
		return
	}
	if found && stored.Status == domain.SheetGenerated {
		return
	}
	sheet := s.buildDRSheet(ctx, date, now)
	if err := s.drSheets.SaveDRSheet(ctx, sheet); err != nil {
		if ctx.Err() == nil {
			slog.Error("the day's DR sheet could not be saved", "date", date, "error", err)
		}
		return
	}
	if sheet.Status == domain.SheetGenerated {
		slog.Info("DR sheet taken", "date", date, "groups", len(sheet.Groups))
	}
}

// buildDRSheet freezes every group as it now stands. A group the job has not
// reached is in the snapshot as one nobody has judged, never as one with
// nothing wrong.
func (s *Server) buildDRSheet(ctx context.Context, date string, now time.Time) store.DRSheet {
	sheet := store.DRSheet{
		Date: date, Timezone: s.siteLocation().String(), GeneratedAt: now,
		Status: domain.SheetGenerated, Groups: []store.DRSheetGroup{},
	}
	groups := s.store.ListProtectionGroups()
	ids := make([]string, 0, len(groups))
	for _, group := range groups {
		ids = append(ids, group.ID)
	}
	rows, err := s.readiness.GroupReadinessRows(ctx, ids)
	if err != nil {
		sheet.Status, sheet.FailureReason = domain.SheetFailed, drSheetFailureReason
		return sheet
	}
	stored := make(map[string]domain.GroupReadiness, len(rows))
	for _, row := range rows {
		stored[row.GroupID] = row
	}
	for _, group := range groups {
		judged, ok := stored[group.ID]
		if !ok {
			sheet.Groups = append(sheet.Groups, store.DRSheetGroup{
				Status: store.ReadinessAwaitingEvaluation,
				Readiness: domain.GroupReadiness{
					GroupID: group.ID, GroupName: group.Name, Verdict: domain.ReadinessUnknown,
					Events: []domain.EventReadiness{}, NotChecked: []domain.ReadinessUnchecked{},
				},
			})
			continue
		}
		// The name as the group is called now, with the verdict as it was
		// judged: a renamed group is the same group.
		judged.GroupName = group.Name
		sheet.Groups = append(sheet.Groups, store.DRSheetGroup{Readiness: judged, Status: store.ReadinessEvaluated})
	}
	return sheet
}

// drSheetFailureReason is what a failed day tells its readers. Every reader
// with protection-groups:read sees it, so it names the class of failure and the
// server's log keeps the error itself.
const drSheetFailureReason = "the recovery verdicts could not be read"
