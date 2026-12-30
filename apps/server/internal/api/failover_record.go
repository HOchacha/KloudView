package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The record of one failover: one page, and one download.
//
// Both come from the same reading, so the page somebody signs and the document
// they send an examiner cannot say different things. The download is plain
// text rather than a PDF on purpose: it has to be readable on a laptop at a
// recovery site with nothing installed on it, and a format this product
// generates itself is a format nobody has to trust a library for.

func (s *Server) getFailoverRecord(w http.ResponseWriter, r *http.Request) {
	report, ok := s.loadFailoverReport(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) downloadFailoverRecord(w http.ResponseWriter, r *http.Request) {
	report, ok := s.loadFailoverReport(w, r)
	if !ok {
		return
	}
	body := failoverRecordText(report.FailoverRecord)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	// The run id and the drill marking are both in the file name, so a folder
	// of these cannot have a drill filed as the real thing.
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q",
		fmt.Sprintf("kloudview-failover-%s-%s.txt", strings.ToLower(report.DrillWords), report.RunID)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
}

// loadFailoverReport reads one run's record, after the permission checks a run
// and its group both need, with what the group's other runs say about it.
func (s *Server) loadFailoverReport(w http.ResponseWriter, r *http.Request) (failoverReportBody, bool) {
	if s.runsUnavailable(w) {
		return failoverReportBody{}, false
	}
	run, found, err := s.runs.Run(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "store_error", "the run could not be read")
		return failoverReportBody{}, false
	}
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "run not found")
		return failoverReportBody{}, false
	}
	if !s.authorizeAllTargets(r, "runbook-runs", "read", run.TargetIDs) {
		writeError(w, http.StatusForbidden, "access_denied", "target resource scope is not assigned")
		return failoverReportBody{}, false
	}
	if run.GroupID == "" {
		writeError(w, http.StatusBadRequest, "not_a_failover",
			"this run is not a group's failover, so there is no failover record of it. Read the run itself")
		return failoverReportBody{}, false
	}
	group, inStore := s.store.ProtectionGroup(run.GroupID)
	if inStore && !s.authorizeConfiguredScope(r, protectionGroupResource, "read", "", group.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "protection group scope is not assigned")
		return failoverReportBody{}, false
	}
	report, err := s.failoverReport(r.Context(), group, run)
	if err != nil {
		writeError(w, http.StatusBadGateway, "report_unreadable", "a record this report is read from could not be read")
		return failoverReportBody{}, false
	}
	return report, true
}

// failoverRecordOf is one run's record, read whole. The record's own page, the
// readiness job and both reports go through here, so none of them can say
// something about a run that another does not.
//
// An error is a declaration that could not be read. The record comes back
// without one, which says that nothing declared this run, so a caller that
// hands the record to a person has to refuse instead.
func (s *Server) failoverRecordOf(ctx context.Context, group domain.ProtectionGroup, run domain.RunbookRun, now time.Time) (domain.FailoverRecord, error) {
	input := domain.RecordInput{
		Run: run, Group: group, Kind: failoverKindOf(run), NodeNames: map[string]string{}, Now: now,
	}
	for _, node := range run.TargetIDs {
		if resource, ok := s.store.Resource(node); ok {
			input.NodeNames[node] = resource.DisplayName()
		}
	}
	input.Profile, input.ProfileKnown = domain.Profile(group.ProfileID, group.ProfileVersion)
	var unread error
	if s.declarations != nil && run.DeclarationID != "" {
		declaration, ok, err := s.declarations.Declaration(ctx, run.DeclarationID)
		if err == nil && ok {
			input.Declaration = &declaration
		}
		unread = err
	}
	return domain.BuildFailoverRecord(input), unread
}

// failoverKindOf is which of the three a run was.
//
// The run stores it, set from the plan the approver was shown. The fallback
// below reads the procedure's name and is only for runs from before the field
// existed: a name is typed by a person and kept by a copy, so "Failback of the
// ledger, second attempt" read as a failover and the record said so.
func failoverKindOf(run domain.RunbookRun) string {
	if run.Kind != "" {
		return run.Kind
	}
	switch {
	case strings.HasPrefix(run.RunbookName, "Planned switch"):
		return domain.PlanPlannedSwitch
	case strings.HasPrefix(run.RunbookName, "Failback"):
		return domain.PlanFailback
	default:
		return domain.PlanFailover
	}
}

// failoverRecordText is the download. Plain text, in the order somebody reads
// it: what this was, who decided, how long it took, which servers were stopped
// and how, what was lost, every step, and last -- deliberately last, because it
// is what a reader should leave with -- everything this record cannot say.
func failoverRecordText(record domain.FailoverRecord) string {
	var out strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&out, format+"\n", args...) }
	line("KLOUDVIEW FAILOVER RECORD -- %s", record.DrillWords)
	line("=========================================================================")
	line("Group:        %s (%s)", record.GroupName, record.GroupID)
	line("Procedure:    %s", record.Kind)
	line("Run:          %s", record.RunID)
	line("Outcome:      %s", record.Status)
	line("Generated:    %s", record.GeneratedAt.UTC().Format(time.RFC3339))
	line("")
	line("WHO DECIDED THIS")
	line("-------------------------------------------------------------------------")
	line("Declared by:  %s", orNobody(record.DeclaredBy))
	line("  saw:        %s", orNobody(record.Observed))
	line("  because:    %s", orNobody(record.Why))
	line("Approved by:  %s", orNobody(record.ApprovedBy))
	line("  because:    %s", orNobody(record.ApprovalWhy))
	line("Started by:   %s", orNobody(record.StartedBy))
	if record.TwoPeople {
		line("Two people:   yes")
	} else {
		line("Two people:   NO -- read this before anything else on this page")
	}
	line("")
	line("WHAT IT WAS HELD AGAINST")
	line("-------------------------------------------------------------------------")
	for _, words := range targetText(record.Target) {
		line("%s", words)
	}
	line("")
	if len(record.Parts) > 0 {
		line("WHAT WAS REHEARSED AND WHAT WAS NOT")
		line("-------------------------------------------------------------------------")
		for _, part := range record.Parts {
			line("%-48s %s", partText[part.Code], partStateText[part.State])
		}
		for _, code := range record.NotRehearsed {
			for index, words := range wrapWords(neverText[code], 88) {
				if index == 0 {
					line("  - %s", words)
				} else {
					line("    %s", words)
				}
			}
		}
		line("")
	}
	line("HOW LONG IT TOOK")
	line("-------------------------------------------------------------------------")
	line("%s", record.Article)
	line("  %s", record.ArticleText)
	line("  %s", record.ArticleEnglish)
	if record.ArticleNote != "" {
		line("  NOTE: %s", record.ArticleNote)
	}
	line("")
	line("Declared:     %s", momentWords(record.Timing.DeclaredAt))
	line("Approved:     %s", momentWords(record.Timing.ApprovedAt))
	line("Started:      %s", momentWords(record.Timing.StartedAt))
	line("First fence:  %s", momentOrUnknown(record.Timing, record.Timing.FirstFenceAt, domain.TimingFirstFence))
	line("Promoted:     %s", momentOrUnknown(record.Timing, record.Timing.PromotedAt, domain.TimingPromoted))
	proven := momentOrUnknown(record.Timing, record.Timing.ProvenAt, domain.TimingProven)
	if record.Timing.ProofNotAsked {
		proven = "(not asked -- no step in this run asks the service)"
	}
	line("Proven:       %s", proven)
	line("Measured:     %s", record.Timing.Words)
	if record.Ceiling != nil {
		line("Rule:         %s", record.Ceiling.Words)
	} else {
		line("Rule:         this group's criteria profile names no limit on the recovery time, so the figure above")
		line("              is held only against the objective its operator wrote down")
	}
	line("")
	line("WHICH SERVERS COULD HAVE BEEN WRITING, AND HOW EACH WAS STOPPED")
	line("-------------------------------------------------------------------------")
	for _, fence := range record.Fences {
		word := fence.How
		switch word {
		case "":
			word = "NOTHING SETTLED IT"
		case domain.SettledProven:
			word = "REPORTED OFF BY ITS CONTROLLER"
		}
		line("%-28s %s", fence.Name, strings.ToUpper(word))
		line("    %s", fence.Words)
		if fence.Evidence != "" {
			line("    evidence: %s", fence.Evidence)
		}
	}
	reported := record.ReportedOff()
	line("Held down, proven on the host: %d.", record.Proven-reported)
	line("Reported off by the controller, with nothing reading the server: %d.", reported)
	line("Attested (a person's word, not a measurement): %d.", record.Attested)
	line("")
	line("WHAT WAS LOST")
	line("-------------------------------------------------------------------------")
	line("Shown to the approver: %s", orNobody(record.Loss.Summary))
	line("Read at the promote:   %s", record.MeasuredLossWords)
	if record.RPOMinutes != nil {
		line("Objective:             %d minutes", *record.RPOMinutes)
	} else {
		line("Objective:             this group committed to none")
	}
	if record.PointCeiling != nil {
		line("Rule:                  %s", record.PointCeiling.Words)
	}
	line("")
	line("EVERY STEP")
	line("-------------------------------------------------------------------------")
	for _, step := range record.Steps {
		took := "--"
		if step.Seconds != nil {
			took = fmt.Sprintf("%ds", *step.Seconds)
		}
		line("%3d. [%-9s] %-7s %s", step.Index+1, step.Status, took, step.Name)
		if step.TargetID != "" {
			line("       on %s", step.TargetID)
		}
		if step.Evidence != "" {
			line("       %s", step.Evidence)
		}
		if step.Error != "" {
			line("       problem: %s", step.Error)
		}
		if step.Reruns > 0 {
			line("       this step did not take the first time. It was sent %d times, %d of them because a person",
				step.Attempts, step.Reruns)
			line("       looked at the host and asked for it again. What it said each time is on this run's timeline")
		}
		// Most of what lands in Decision is the engine's own outcome for the
		// step -- "the node reported it done", a failure policy,
		// "the branch went another way". Labelling all of it "a person
		// decided" put a human behind every one of them in the record a bank
		// is judged on. Where a person really did decide, the decision says
		// so itself and names them, so a neutral label loses nothing and
		// stops the record claiming decisions nobody made.
		if step.Decision != "" {
			line("       decision: %s", step.Decision)
		}
		// Their own words, under the decision, wrapped so a printed record
		// does not run off the page. This is what an examiner asks for when a
		// step was overridden, and it used to live only on the timeline.
		if step.WaitedSeconds != nil {
			line("       this step then waited %s for somebody to answer it, which is not counted in the",
				domain.TrafficDuration(*step.WaitedSeconds))
			line("       duration above: that is how long the step itself took")
		}
		if step.Observation != "" {
			line("       %s wrote:", step.ObservedBy)
			for _, wrapped := range wrapWords(step.Observation, 66) {
				line("         %s", wrapped)
			}
		}
	}
	line("")
	if len(record.Obligations) > 0 {
		line("WHAT THIS COUNTS TOWARDS")
		line("-------------------------------------------------------------------------")
		for _, obligation := range record.Obligations {
			word := "not counted here"
			if obligation.Counts {
				word = "counted here as this year's switchover drill"
			}
			line("%s (%s %s): %s", obligation.Code, obligation.Document, obligation.Article, word)
			line("    %s", obligation.Text)
			line("    %s", obligation.Reason)
		}
		line("")
	}
	if due := record.NextDue; due != nil {
		line("WHEN THE NEXT ONE FALLS DUE")
		line("-------------------------------------------------------------------------")
		if due.DueAt != nil {
			line("Due:          %s, a year after %s", momentWords(due.DueAt), momentWords(due.LastAt))
		} else {
			line("Due:          open. No drill on record stands as a proof, so there is no date to count from")
		}
		for _, basis := range due.Basis {
			if basis.ProductRule() {
				line("Basis:        KloudView's own rule. No document this group follows asks this of it")
			} else {
				line("Basis:        %s %s", basis.Document, basis.Article)
			}
		}
		line("")
	}
	line("WHAT THIS DOCUMENT IS NOT")
	line("-------------------------------------------------------------------------")
	line("What counts, what stands as a proof and what is overdue are KloudView's own rules, not a")
	line("published standard. This record does not show that any law or regulation is met, and it does")
	line("not replace the report the firm itself makes to its authority.")
	line("")
	line("WHAT THIS RECORD CANNOT SAY")
	line("-------------------------------------------------------------------------")
	for _, unknown := range record.Unknowns {
		line("  - %s", unknown)
	}
	return out.String()
}

func orNobody(value string) string {
	if strings.TrimSpace(value) == "" {
		return "(nothing recorded)"
	}
	return value
}

func momentWords(at *time.Time) string {
	if at == nil {
		return "(never)"
	}
	return at.UTC().Format(time.RFC3339)
}

// momentOrUnknown is momentWords for the three moments a step sets, where a
// missing time has two meanings. "(never)" is a claim, and it is only this
// record's to make when the step that would have set the moment did not run.
// Where that step was sent and never answered, the answer is that nobody can
// say -- and the words say to go and read the host, because the run body and
// the closing section of this same record both say the outcome cannot be
// established, and this is the field a reader checks first.
func momentOrUnknown(timing domain.FailoverTiming, at *time.Time, moment string) string {
	if at == nil && timing.Unplaceable(moment) {
		return "(not known -- the step was sent and never answered; read the host)"
	}
	return momentWords(at)
}

// wrapWords breaks a person's own sentence into lines of at most width
// characters, on spaces, so a printed record keeps its shape. A single word
// longer than the width is left whole: breaking an identifier or a unit name in
// half would make the record wrong rather than tidy.
func wrapWords(text string, width int) []string {
	words := strings.Fields(text)
	if len(words) == 0 {
		return nil
	}
	lines := []string{}
	current := words[0]
	for _, word := range words[1:] {
		if len(current)+1+len(word) > width {
			lines = append(lines, current)
			current = word
			continue
		}
		current += " " + word
	}
	return append(lines, current)
}

// The words the plain text record uses. The console writes its own in both
// languages from the same codes.
var partText = map[string]string{
	"two-people":       "Declared by one person, approved by another",
	"old-side-stopped": "The old side stopped from writing",
	"position-read":    "The copy's position read before the promote",
	"promoted":         "The recovery side promoted",
	"traffic-moved":    "The group's traffic moved",
	"service-proven":   "The service confirmed from outside its hosts",
	"way-back":         "The way home, by the runs known now",
}

var partStateText = map[string]string{
	domain.PartDone:        "carried out",
	domain.PartAttested:    "ATTESTED, not measured",
	domain.PartFailed:      "FAILED",
	domain.PartUnknown:     "NOT KNOWN: sent and never answered",
	domain.PartNotRun:      "not carried out",
	domain.PartNotIncluded: "not part of this run",
}

var neverText = map[string]string{
	"people":           "Not recorded: whether people followed the firm's own manual, call tree and staffing plan.",
	"customers":        "Not recorded: whether every customer reached the recovery side.",
	"authority-report": "Not recorded: whether the result was reported to an authority. That is the firm's to do.",
}

func targetText(target domain.TargetAccount) []string {
	minutes := func(value *int) string {
		if value == nil {
			return "none set"
		}
		return fmt.Sprintf("%d minutes", *value)
	}
	published := func(limit *domain.CriteriaTarget) string {
		switch {
		case limit == nil:
			return "no published figure: this group names no tier its profile has"
		case limit.Source.Article == "":
			return "the document sets none"
		}
		return limit.Text + " (" + limit.Source.Article + ")"
	}
	lines := []string{
		"Follows:      " + orNobody(target.Document),
		"Tier:         " + orNobody(target.Tier),
		"Time:         " + minutes(target.RTOMinutes) + "; published: " + published(target.RTO),
		"Data loss:    " + minutes(target.RPOMinutes) + "; published: " + published(target.RPO),
	}
	if target.Frozen {
		return append(lines, "As it stood:  "+momentWords(&target.RecordedAt))
	}
	return append(lines, "This run kept no copy of its target, so these are the group's figures as they read now.")
}
