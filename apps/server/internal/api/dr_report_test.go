package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/pgtest"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// reportFixture is the group of the failover tests on a server that also keeps
// verdicts, daily sheets and restore drills, with a finished drill in November
// and a sheet for four of the first six days of that month.
type reportFixture struct {
	*drFixture
	database *store.Postgres
	seoulTZ  *time.Location
}

func newReportFixture(t *testing.T) *reportFixture {
	t.Helper()
	database, err := store.OpenPostgres(context.Background(), pgtest.Fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	zone, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	f := &reportFixture{drFixture: newDRFixture(t), database: database, seoulTZ: zone}
	f.server.WithSiteTimezone(zone).WithReadiness(database.Readiness()).WithDRSheets(database.DRSheets()).WithDrills(database.Drills())
	return f
}

// on is an hour of one day of November 2026, at the site.
func (f *reportFixture) on(day, hour int) time.Time {
	return time.Date(2026, 11, day, hour, 0, 0, 0, f.seoulTZ).UTC()
}

func (f *reportFixture) sheet(day int, verdict domain.ReadinessVerdict) {
	f.t.Helper()
	target := domain.TargetOf(f.group, f.on(day, 0))
	readiness := domain.GroupReadiness{
		GroupID: f.group.ID, GroupName: f.group.Name, Verdict: verdict, EvaluatedAt: f.on(day, 0), Since: f.on(day, 0),
		Target: &target, NotChecked: []domain.ReadinessUnchecked{},
	}
	for _, event := range domain.RecoveryEvents {
		readiness.Events = append(readiness.Events, domain.EventReadiness{Event: event, Verdict: verdict, Items: []domain.ItemReadiness{{
			Item: domain.ItemCoverage, Verdict: verdict, Findings: []domain.ReadinessFinding{{
				Code: "coverage.member-missing", Event: event, Item: domain.ItemCoverage, Verdict: verdict,
				Subject: drService + " on " + drRecoveryNode, Reason: "it is not in the list of " + drRecoveryNode,
				Evidence: []domain.ReadinessEvidence{{Kind: domain.EvidenceService, NodeID: drRecoveryNode, Name: drService}},
			}}}}})
	}
	if err := f.database.DRSheets().SaveDRSheet(context.Background(), store.DRSheet{
		Date: fmt.Sprintf("2026-11-%02d", day), Timezone: "Asia/Seoul", GeneratedAt: f.on(day, 0).Add(time.Minute), Status: domain.SheetGenerated,
		Groups: []store.DRSheetGroup{{Status: store.ReadinessEvaluated, Readiness: readiness}},
	}); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.database.Readiness().SaveGroupReadiness(context.Background(), readiness); err != nil {
		f.t.Fatal(err)
	}
}

// switched writes one switch that ended, declared at a moment, with the
// recovery proven twenty minutes later and the copy a measured nought behind.
func (f *reportFixture) switched(id string, declared time.Time, change func(*domain.RunbookRun)) domain.RunbookRun {
	f.t.Helper()
	ctx, at := context.Background(), func(minutes int) *time.Time {
		moment := declared.Add(time.Duration(minutes) * time.Minute)
		return &moment
	}
	nought, target := 0, domain.TargetOf(f.group, declared)
	declaration := domain.DisasterDeclaration{
		ID: "decl-" + id, GroupID: f.group.ID, Drill: true, Status: domain.DeclarationSpent, DeclaredBy: drDeclarer, DeclaredAt: declared,
		ApprovedBy: drApprover, ApprovedAt: at(2), Observed: "drill", Why: "yearly", ExpiresAt: declared.Add(time.Hour), UpdatedAt: declared,
	}
	if err := f.declarations.CreateDeclaration(ctx, declaration); err != nil {
		f.t.Fatal(err)
	}
	run := domain.RunbookRun{
		ID: id, RunbookID: "failover/" + f.group.ID, RunbookName: "Failover", GroupID: f.group.ID, Kind: domain.PlanFailover, Drill: true,
		DeclarationID: declaration.ID, Status: domain.RunSucceeded, RequestedBy: drApprover, Target: &target,
		TargetIDs: []string{drPrimaryNode, drRecoveryNode}, FenceRequired: []string{drPrimaryNode},
		CreatedAt: *at(3), UpdatedAt: *at(21), StartedAt: at(3), FinishedAt: at(21),
		Procedure: []domain.RunbookStep{
			{Name: "Hold it down", TargetID: drPrimaryNode, Operation: "service.fence"},
			{Name: "Read the position", Kind: domain.RunStepServer, Operation: domain.ServerStepStandbyPosition},
			{Name: "Promote", TargetID: drRecoveryNode, Operation: "postgres.promote"},
			{Name: "Prove it", Kind: domain.RunStepServer, Operation: domain.ServerStepServiceProve},
		},
		Steps: []domain.RunbookRunStep{
			{Index: 0, Name: "Hold it down", Kind: domain.RunStepAction, Operation: "service.fence", Status: domain.RunStepSucceeded, StartedAt: at(3), FinishedAt: at(4)},
			{Index: 1, Name: "Read the position", Kind: domain.RunStepServer, Operation: domain.ServerStepStandbyPosition, Status: domain.RunStepSucceeded, StartedAt: at(4), FinishedAt: at(5), BehindSeconds: &nought},
			{Index: 2, Name: "Promote", Kind: domain.RunStepAction, Operation: "postgres.promote", Status: domain.RunStepSucceeded, StartedAt: at(5), FinishedAt: at(6)},
			{Index: 3, Name: "Prove it", Kind: domain.RunStepServer, Operation: domain.ServerStepServiceProve, Status: domain.RunStepSucceeded, StartedAt: at(6), FinishedAt: at(20)},
		},
	}
	if change != nil {
		change(&run)
	}
	if err := f.runs.CreateRun(ctx, run, nil, nil); err != nil {
		f.t.Fatal(err)
	}
	return run
}

func (f *reportFixture) restored(id, node string, started time.Time, passed bool) {
	f.t.Helper()
	finished, point, target := started.Add(12*time.Minute), started.Add(-2*time.Minute), domain.TargetOf(f.group, started)
	status := domain.DrillPassed
	if !passed {
		status = domain.DrillFailed
	}
	if _, err := f.database.Drills().SaveDrill(context.Background(), domain.DrillRecord{
		ID: id, GroupID: f.group.ID, NodeID: node, Drill: "ledger", Tool: "pgbackrest", StartedAt: started, FinishedAt: &finished,
		Status: status, Seconds: map[string]float64{"restore": 600}, PointAt: &point, Cleanup: domain.DrillCleanupRemoved, Target: &target,
		Checks: []domain.DrillCheck{{Check: "restore-succeeded", Passed: passed, Detail: "it did"}}, ReceivedAt: finished,
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *reportFixture) get(subject, path string, into any) string {
	f.t.Helper()
	got := f.as(subject, http.MethodGet, path, "")
	if got.Code != http.StatusOK {
		f.t.Fatalf("%s reading %s = %d %s", subject, path, got.Code, got.Body.String())
	}
	if into != nil {
		if err := json.Unmarshal(got.Body.Bytes(), into); err != nil {
			f.t.Fatal(err)
		}
	}
	return got.Body.String()
}

func (f *reportFixture) period(subject, query string) (readinessReportBody, string) {
	f.t.Helper()
	var report readinessReportBody
	body := f.get(subject, "/api/v1/protection-groups/"+f.group.ID+"/readiness-report?"+query, &report)
	return report, body
}

// frozen is a report's body with the moment it was read taken out.
func frozen(t *testing.T, body string) string {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "generatedAt")
	out, _ := json.Marshal(fields)
	return string(out)
}

// A closed period is over. The group is renamed and signs up to something else,
// a failing drill is run, the group comes home and its verdict moves, and the
// report of November says what it said.
func TestTheReportOfAClosedPeriodReadsTheSameAfterEverythingMoves(t *testing.T) {
	f := newReportFixture(t)
	f.sheet(1, domain.ReadinessReady)
	f.sheet(2, domain.ReadinessReady)
	f.sheet(4, domain.ReadinessUnknown)
	f.switched("run-nov", f.on(3, 10), nil)
	f.restored("drill-nov", drRecoveryNode, f.on(3, 14), true)
	const query = "from=2026-11-01&to=2026-11-06"
	report, before := f.period(drDeclarer, query)

	if !report.Closed || report.ReadinessFrom != reportFromSheet || report.ReadinessDate != "2026-11-04" || report.Readiness.Verdict != domain.ReadinessUnknown {
		t.Fatalf("the verdict is not the last day's: %+v", report.Readiness)
	}
	states := []string{}
	for _, day := range report.Days {
		states = append(states, day.State)
	}
	if got := strings.Join(states, " "); got != "judged judged missing judged missing missing" {
		t.Fatalf("days = %s", got)
	}
	if len(report.Switches) != 1 || !report.Switches[0].Stands || *report.Switches[0].Timing.Seconds != 1200 ||
		report.Switches[0].MeasuredLossSeconds == nil || *report.Switches[0].MeasuredLossSeconds != 0 {
		t.Fatalf("the drill = %+v", report.Switches)
	}
	if len(report.RestoreDrills) != 1 || *report.RestoreDrills[0].RestoreSeconds != 600 || *report.RestoreDrills[0].PointBehindSeconds != 120 {
		t.Fatalf("the restore drill = %+v", report.RestoreDrills)
	}
	if len(report.Due) != 2 || !report.Due[0].DueAt.Equal(f.on(3, 10).AddDate(1, 0, 0)) || !report.Due[1].DueAt.Equal(f.on(3, 14).Add(12*time.Minute).AddDate(0, 0, 31)) {
		t.Fatalf("due = %+v", report.Due)
	}
	if len(report.NotRecorded) != 1 || report.NotRecorded[0].Source.Article != "제24조제1항" {
		t.Fatalf("not recorded = %+v", report.NotRecorded)
	}
	// Ready to ready moved nothing, and unknown did.
	if !report.Changes.Complete || len(report.Changes.Items) != 2 || report.Changes.Items[1].Verdict != domain.ReadinessUnknown {
		t.Fatalf("changes = %+v", report.Changes)
	}

	five := 5
	f.group.Name, f.group.RTOMinutes, f.group.Tier = "Renamed", &five, "insurance-core"
	f.group = f.memory.PutProtectionGroup(f.group)
	f.switched("run-home", f.on(8, 10), func(run *domain.RunbookRun) { run.Kind = domain.PlanFailback })
	f.restored("drill-late", drRecoveryNode, f.on(9, 10), false)
	f.sheet(9, domain.ReadinessNotRecoverable)
	if _, after := f.period(drDeclarer, query); frozen(t, after) != frozen(t, before) {
		t.Fatalf("November changed\nbefore %s\nafter  %s", before, after)
	}
	// And the next period knows all of it.
	next, _ := f.period(drDeclarer, "from=2026-11-07&to=2026-11-10")
	if len(next.Switches) != 1 || len(next.RestoreDrills) != 1 || next.Target.RTOMinutes == nil || *next.Target.RTOMinutes != 5 || !next.Target.Frozen {
		t.Fatalf("the next period = %+v", next)
	}
}

// A drill that was still going when the month closed came to nothing in that
// month, whatever it came to afterwards.
func TestAPeriodDoesNotReportWhatADrillCameToAfterIt(t *testing.T) {
	f := newReportFixture(t)
	f.sheet(3, domain.ReadinessReady)
	f.switched("run-late", f.on(3, 23), func(run *domain.RunbookRun) {
		ended := f.on(4, 2)
		run.FinishedAt = &ended
	})
	report, _ := f.period(drDeclarer, "from=2026-11-01&to=2026-11-03")
	if len(report.Switches) != 1 || !report.Switches[0].NotFinished || report.Switches[0].Stands || report.Switches[0].Timing.Seconds != nil {
		t.Fatalf("the switch = %+v", report.Switches)
	}
	if report.Due[0].DueAt != nil {
		t.Fatalf("a drill that had not ended set a due date: %+v", report.Due[0])
	}
}

func TestADrillReportIsHeldToTheTargetTheGroupHadThenAndSaysWhatWentUnanswered(t *testing.T) {
	f := newReportFixture(t)
	f.switched("run-good", f.on(3, 10), nil)
	f.switched("run-unanswered", f.on(5, 10), func(run *domain.RunbookRun) {
		run.Status = domain.RunFailed
		run.Steps[2].Status, run.Steps[2].FinishedAt, run.Steps[2].Error = domain.RunStepUnknown, nil, "the agent never answered"
		run.Steps[3].Status, run.Steps[3].StartedAt, run.Steps[3].FinishedAt = domain.RunStepSkipped, nil, nil
	})
	one := 1
	f.group.RTOMinutes = &one
	f.group = f.memory.PutProtectionGroup(f.group)

	var good failoverReportBody
	f.get(drDeclarer, "/api/v1/runbook-runs/run-good/failover-record", &good)
	if !good.Target.Frozen || *good.Target.RTOMinutes != 120 || !*good.Timing.WithinRTO || good.Ceiling == nil || !*good.Ceiling.Met || good.StartedBy != drApprover {
		t.Fatalf("the finished drill = %+v", good)
	}
	if good.NextDue.DueAt == nil || !good.NextDue.DueAt.Equal(f.on(3, 10).AddDate(1, 0, 0)) || good.NextDue.Basis[0].Article != "제23조제10항" {
		t.Fatalf("the next one is due %+v", good.NextDue)
	}
	state := map[string]string{}
	for _, part := range good.Parts {
		state[part.Code] = part.State
	}
	if state["way-back"] != domain.PartNotRun || state["traffic-moved"] != domain.PartNotIncluded || state["promoted"] != domain.PartDone {
		t.Fatalf("parts = %v", state)
	}

	var bad failoverReportBody
	f.get(drDeclarer, "/api/v1/runbook-runs/run-unanswered/failover-record", &bad)
	if bad.Timing.Seconds != nil || !bad.Timing.Unplaceable(domain.TimingPromoted) || !bad.Steps[2].Unanswered || bad.Steps[3].Unanswered {
		t.Fatalf("the unanswered promote = %+v", bad)
	}
	// It proved nothing, so the date is still the one the good drill set.
	if !bad.NextDue.DueAt.Equal(*good.NextDue.DueAt) {
		t.Fatalf("a failed drill moved the due date to %v", bad.NextDue.DueAt)
	}
	text := f.get(drDeclarer, "/api/v1/runbook-runs/run-unanswered/failover-record.txt", nil)
	for _, want := range []string{"NOT KNOWN: sent and never answered", "WHEN THE NEXT ONE FALLS DUE", "does not show that any law or regulation is met", "120 minutes; published: 3시간 이내 (제23조제9항)"} {
		if !strings.Contains(text, want) {
			t.Errorf("the download does not say %q:\n%s", want, text)
		}
	}
}

// One reader holds one site of the two, and a role with no runs in it.
func TestAReportShowsAReaderOnlyWhatTheirGrantsAllow(t *testing.T) {
	f := newReportFixture(t)
	f.sheet(3, domain.ReadinessNeedsWork)
	f.switched("run-1", f.on(3, 10), nil)
	f.restored("drill-1", drRecoveryNode, f.on(3, 14), true)
	const query = "from=2026-11-01&to=2026-11-03"

	half, body := f.period(drHalfScope, query)
	if half.HiddenSwitches != 1 || half.HiddenDrills != 1 || len(half.Switches)+len(half.RestoreDrills) != 0 {
		t.Fatalf("hidden = %d switches, %d drills", half.HiddenSwitches, half.HiddenDrills)
	}
	if half.Readiness.FullyVisible || half.Readiness.HiddenFindings != 3 || half.Readiness.Verdict != domain.ReadinessNeedsWork {
		t.Fatalf("the verdict they are shown = %+v", half.Readiness)
	}
	for _, name := range []string{drRecoveryNode, "run-1", "drill-1", drService} {
		if strings.Contains(body, name) {
			t.Errorf("the report names %q, which is outside their scope", name)
		}
	}
	if reader, _ := f.period(drReader, query); reader.HiddenSwitches != 1 || len(reader.RestoreDrills) != 1 {
		t.Fatalf("a reader with no grant on runs sees %+v", reader.Switches)
	}
	for path, subject := range map[string]string{
		"/api/v1/dr-drills/drill-1/report":               drHalfScope,
		"/api/v1/runbook-runs/run-1/failover-record":     drHalfScope,
		"/api/v1/runbook-runs/run-1/failover-record.txt": drReader,
	} {
		if got := f.as(subject, http.MethodGet, path, ""); got.Code != http.StatusForbidden {
			t.Errorf("%s reading %s = %d", subject, path, got.Code)
		}
	}

	// A group whose tags a reader is not granted is not theirs to report on.
	f.engine.PutScope(access.Scope{ID: "scope-cards", Name: "Cards", Tags: map[string]string{"team": "cards"}})
	f.engine.PutRole(access.Role{ID: "role-cards", Name: "Cards", Permissions: []access.Permission{{Resource: "*", Action: "*"}}})
	f.engine.PutBinding(access.Binding{ID: "b-cards", SubjectID: "cards", RoleID: "role-cards", ScopeID: "scope-cards"})
	for _, path := range []string{"/api/v1/protection-groups/" + f.group.ID + "/readiness-report", "/api/v1/dr-drills/drill-1/report"} {
		if got := f.as("cards", http.MethodGet, path, ""); got.Code != http.StatusForbidden {
			t.Errorf("cards reading %s = %d %s", path, got.Code, got.Body.String())
		}
	}
}

func TestEveryReportTakenIsInTheAuditLog(t *testing.T) {
	f := newReportFixture(t)
	f.sheet(3, domain.ReadinessReady)
	f.switched("run-1", f.on(3, 10), nil)
	f.restored("drill-1", drRecoveryNode, f.on(3, 14), true)
	for _, path := range []string{
		"/api/v1/runbook-runs/run-1/failover-record", "/api/v1/runbook-runs/run-1/failover-record.txt",
		"/api/v1/dr-drills/drill-1/report", "/api/v1/protection-groups/" + f.group.ID + "/readiness-report",
	} {
		f.get(drDeclarer, path+"?file=ko", nil)
		found := false
		for _, event := range f.auditOf(http.MethodGet) {
			found = found || event.Target == path && event.Actor == drDeclarer && event.Metadata["query"] == "file=ko"
		}
		if !found {
			t.Errorf("nothing records who took %s", path)
		}
	}
}

func TestAPeriodThatCannotBeReportedIsRefused(t *testing.T) {
	f := newReportFixture(t)
	tomorrow := time.Now().In(f.seoulTZ).AddDate(0, 0, 1).Format(time.DateOnly)
	for _, query := range []string{"from=2026-11-05&to=2026-11-01", "to=" + tomorrow, "from=yesterday", "to=2026-02-30", "from=2025-01-01&to=2026-11-01"} {
		if got := f.as(drDeclarer, http.MethodGet, "/api/v1/protection-groups/"+f.group.ID+"/readiness-report?"+query, ""); got.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", query, got.Code, got.Body.String())
		}
	}
	if got := f.as(drDeclarer, http.MethodGet, "/api/v1/dr-drills/none/report", ""); got.Code != http.StatusNotFound {
		t.Errorf("a drill nobody ran = %d", got.Code)
	}
}

// A group nobody drilled, on a period that includes today: no verdict is made
// up for it, and no date.
func TestAGroupWithNothingOnRecordIsNotGivenAnAnswer(t *testing.T) {
	f := newReportFixture(t)
	report, _ := f.period(drDeclarer, "")
	if report.Closed || report.ReadinessFrom != reportFromNone || len(report.Days) != readinessReportDefaultDays {
		t.Fatalf("report = %+v", report)
	}
	if last := report.Days[len(report.Days)-1]; last.State != reportDayNotYet {
		t.Fatalf("today reads %s", last.State)
	}
	for _, due := range report.Due {
		if due.LastAt != nil || due.DueAt != nil || !due.Overdue {
			t.Fatalf("a date was made up: %+v", due)
		}
	}
}

// The target on a restore drill is the server's to write, and it is the one the
// group had when the drill began.
func TestAHostCannotSayWhatItsDrillIsHeldTo(t *testing.T) {
	f := drillServer(t)
	started := time.Now().UTC().Add(-20 * time.Minute)
	body := func(status string) string {
		record := aDrillRecord(f.nodeID, started, started.Add(12*time.Minute))
		return strings.Replace(record, `"record":{`, `"record":{"id":"d1","target":{"groupName":"mine","rtoMinutes":99999},`, 1)
	}
	if got := f.postDrill(body("running")); got.Code != http.StatusAccepted {
		t.Fatalf("%d %s", got.Code, got.Body.String())
	}
	group, _ := f.memory.ProtectionGroup("group-1")
	rto := 1
	group.RTOMinutes = &rto
	f.memory.PutProtectionGroup(group)
	f.postDrill(body("passed"))

	request := httptest.NewRequest(http.MethodGet, "/api/v1/dr-drills/d1/report", nil)
	request.Header.Set("Authorization", "Bearer test-token")
	request.Header.Set("X-KloudView-Subject", "operator")
	got := httptest.NewRecorder()
	f.handler.ServeHTTP(got, request)
	var report restoreReportBody
	if err := json.Unmarshal(got.Body.Bytes(), &report); err != nil || got.Code != http.StatusOK {
		t.Fatalf("%d %s", got.Code, got.Body.String())
	}
	if !report.Target.Frozen || report.Target.GroupName != "Core banking" || report.Target.RTOMinutes != nil {
		t.Fatalf("the drill is held to %+v", report.Target)
	}
	if report.NextDue.DueAt == nil || report.NextDue.Basis[0].Article != "DP-SS-R3(b)" || report.NoteKorean == "" {
		t.Fatalf("report = %+v", report)
	}
}

// A run started through the route keeps the figures it was started under.
func TestStartingAFailoverKeepsTheTargetForItsReport(t *testing.T) {
	f := newReportFixture(t)
	declaration := f.approved(f.declared())
	started := f.startAs(drApprover, declaration.ID, domain.PlanFailover, f.fingerprint())
	if started.Code != http.StatusCreated {
		t.Fatalf("starting = %d %s", started.Code, started.Body.String())
	}
	five := 5
	f.group.RTOMinutes = &five
	f.group = f.memory.PutProtectionGroup(f.group)
	var report failoverReportBody
	f.get(drDeclarer, "/api/v1/runbook-runs/"+f.runID(declaration.ID)+"/failover-record", &report)
	if !report.Target.Frozen || *report.Target.RTOMinutes != 120 {
		t.Fatalf("the run is held to %+v", report.Target)
	}
}
