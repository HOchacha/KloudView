package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// What an operator sees before they approve anything: what is wrong, which
// written procedure fits, whether this host will even allow the restart, and
// what would stop it. Everything below drives the real routes.

// recoveryProposal is the proposal as the console reads it.
type recoveryProposal struct {
	NodeID    string                        `json:"nodeId"`
	Service   string                        `json:"service"`
	Diagnosis domain.ServiceDiagnosisResult `json:"diagnosis"`
	Procedure *struct {
		ID      string               `json:"id"`
		Name    string               `json:"name"`
		Version int                  `json:"version"`
		Steps   []domain.RunbookStep `json:"steps"`
	} `json:"procedure"`
	AllowList           domain.ServiceAllowance `json:"allowList"`
	Database            *domain.DatabaseCaution `json:"database"`
	RecoverFirst        string                  `json:"recoverFirst"`
	WatchSeconds        int                     `json:"watchSeconds"`
	DependenciesLeftOut int                     `json:"dependenciesLeftOut"`
	Refusals            []runRefusal            `json:"refusals"`
}

func (f *engineFixture) propose(service, subject string) recoveryProposal {
	f.t.Helper()
	code, raw := send(f.handler, asSubject(http.MethodGet,
		"/api/v1/resources/"+engineNode+"/service-recovery?service="+service, subject, "", ""))
	if code != http.StatusOK {
		f.t.Fatalf("the proposal for %s -> %d: %s", service, code, raw)
	}
	var proposal recoveryProposal
	if err := json.Unmarshal([]byte(raw), &proposal); err != nil {
		f.t.Fatalf("%v in %s", err, raw)
	}
	return proposal
}

const stepRestartUnit = `{"name":"Restart it","operation":"service.restart","parameters":{"service":"kv-drsvc-ok.service"}}`

// ---- the proposal ----

func TestTheProposalSaysWhatIsWrongAndWhichProcedureFits(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, []string{"/"}, stoppedUnit())

	proposal := f.propose("kv-drsvc-ok.service", "alice")
	if proposal.Diagnosis.Verdict != domain.DiagnosisStopped {
		t.Fatalf("the verdict is %s: %s", proposal.Diagnosis.Verdict, proposal.Diagnosis.Summary)
	}
	if proposal.Procedure == nil || proposal.Procedure.ID != domain.BuiltinServiceRestart {
		t.Fatalf("the procedure offered is %+v", proposal.Procedure)
	}
	// The approver reads the procedure in full before approving, so it comes
	// back whole rather than by name.
	if len(proposal.Procedure.Steps) < 4 {
		t.Fatalf("the proposal carries %d steps", len(proposal.Procedure.Steps))
	}
	if domain.RunStepKind(proposal.Procedure.Steps[0]) != domain.RunStepApproval {
		t.Error("the procedure does not open with the approval")
	}
	if len(proposal.Diagnosis.Evidence) == 0 {
		t.Error("the proposal carries no evidence")
	}
	if proposal.WatchSeconds != domain.DefaultServiceWatchSeconds {
		t.Errorf("the watch is %ds", proposal.WatchSeconds)
	}
}

// Asking for a proposal starts nothing: it is a read, and the engine has no
// run to show for it.
func TestAskingForAProposalStartsNothing(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	f.propose("kv-drsvc-ok.service", "alice")

	runs, err := f.runs.ListRuns(t.Context(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 0 {
		t.Fatalf("reading a proposal started %d runs", len(runs))
	}
}

func TestAServiceThatIsUpIsOfferedNoProcedureAndTheProposalSaysWhy(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, recoveryUnit{
		name: "kv-drsvc-ok.service", active: "active", sub: "running", result: "success",
		unitFileState: "enabled", restarts: restartCount(0), activeEnterAt: "2026-12-29T11:39:25Z",
	})
	proposal := f.propose("kv-drsvc-ok.service", "alice")
	if proposal.Diagnosis.Verdict != domain.DiagnosisRunning {
		t.Fatalf("the verdict is %s", proposal.Diagnosis.Verdict)
	}
	if proposal.Procedure != nil {
		t.Fatalf("a running service was offered %s", proposal.Procedure.ID)
	}
	if strings.TrimSpace(proposal.Diagnosis.Summary) == "" {
		t.Error("nothing says why there is nothing to do")
	}
}

// The dependency to recover first is the first thing that is not up.
func TestTheProposalNamesTheDependencyToRecoverFirst(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-dep.service"}, []string{"/"},
		recoveryUnit{
			name: "kv-drsvc-dep.service", active: "inactive", sub: "dead", result: "success",
			unitFileState: "enabled", restarts: restartCount(0),
			dependsOn: []string{"sysinit.target", "kv-drsvc-base.service"},
		},
		recoveryUnit{
			name: "kv-drsvc-base.service", active: "failed", sub: "failed", result: "exit-code",
			unitFileState: "enabled", restarts: restartCount(0), inactiveEnterAt: "2026-12-29T11:39:25Z",
		},
	)
	proposal := f.propose("kv-drsvc-dep.service", "alice")
	if proposal.Diagnosis.Verdict != domain.DiagnosisDependencyDown {
		t.Fatalf("the verdict is %s: %s", proposal.Diagnosis.Verdict, proposal.Diagnosis.Summary)
	}
	if proposal.RecoverFirst != "kv-drsvc-base.service" {
		t.Fatalf("the proposal says to recover %q first", proposal.RecoverFirst)
	}
	if proposal.Procedure == nil || proposal.Procedure.ID != domain.BuiltinServiceDependency {
		t.Fatalf("the procedure offered is %+v", proposal.Procedure)
	}
}

// The same node, with the dependency as a Type=oneshot -- which is what a
// prep unit, a mount-prep task or a database's check-dir unit actually is.
// The agent lists every unit but describes only the ones a recovery is about,
// so a oneshot arrives with a null dataPaths and the four columns, and the
// services model leaves it out: nothing is unknown about it, it is simply not
// a service this product recovers.
//
// Its STATE is still a fact the node reported, and it is the only thing that
// tells a blocked service from one somebody stopped -- measured on systemd
// 255, the two are byte-for-byte identical in every property. Read without it,
// the service that is blocked is diagnosed "stopped, systemd recorded no
// failure", and the product offers to restart a service that cannot start
// while the thing that is actually broken goes unnamed.
//
// This was found by running the real agent and server against real units: the
// test above passed throughout, because its dependency was a described unit.
func TestAServiceBlockedByAOneshotDependencyIsNotReadAsStopped(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-dep.service"}, []string{"/"},
		recoveryUnit{
			name: "kv-drsvc-dep.service", active: "inactive", sub: "dead", result: "success",
			unitFileState: "enabled", restarts: restartCount(0),
			dependsOn: []string{"kv-drsvc-base.service"},
		},
		recoveryUnit{
			name: "kv-drsvc-base.service", active: "failed", sub: "failed",
			undescribed: true,
		},
	)
	// It is left out of the services list, which is the behaviour this rests
	// on rather than an accident of the fixture.
	code, raw := send(f.handler, asSubject(http.MethodGet,
		"/api/v1/resources/"+engineNode+"/services", "alice", "", ""))
	if code != http.StatusOK {
		t.Fatalf("the services list -> %d: %s", code, raw)
	}
	var listed struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &listed); err != nil {
		t.Fatal(err)
	}
	for _, item := range listed.Items {
		// Not a substring search on the body: the blocked service's own
		// dependsOn names the oneshot, and that is not it being listed.
		if item.Name == "kv-drsvc-base.service" {
			t.Fatal("the oneshot is in the services list, so this test is not about an undescribed unit")
		}
	}

	proposal := f.propose("kv-drsvc-dep.service", "alice")
	if proposal.Diagnosis.Verdict != domain.DiagnosisDependencyDown {
		t.Fatalf("a service blocked by a failed oneshot is diagnosed %s: %s",
			proposal.Diagnosis.Verdict, proposal.Diagnosis.Summary)
	}
	if proposal.RecoverFirst != "kv-drsvc-base.service" {
		t.Fatalf("the proposal says to recover %q first, and the failed oneshot is what blocks it",
			proposal.RecoverFirst)
	}
	// Named in the dependency list with the state the node reported, not as
	// one nobody could read.
	for _, dependency := range proposal.Diagnosis.Dependencies {
		if dependency.Name != "kv-drsvc-base.service" {
			continue
		}
		if dependency.State != string(domain.ServiceFailed) || !dependency.Down {
			t.Fatalf("the oneshot reads as %q, down=%v", dependency.State, dependency.Down)
		}
		return
	}
	t.Fatalf("the oneshot is not among the dependencies: %+v", proposal.Diagnosis.Dependencies)
}

// ---- the allow list ----

// The agent's own allow list is what decides whether a restart can work, so
// the server refuses before the request rather than letting it fail on the
// host, and names the setting and the exact line to change.
func TestAUnitTheHostDoesNotAllowIsRefusedBeforeTheRequest(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"nginx.service", "redis.service"}, nil, stoppedUnit())

	proposal := f.propose("kv-drsvc-ok.service", "alice")
	if !proposal.AllowList.Known || proposal.AllowList.Allowed {
		t.Fatalf("the allow list reads %+v", proposal.AllowList)
	}
	if proposal.AllowList.Setting != "KLOUDVIEW_ALLOWED_SERVICES" {
		t.Errorf("the setting is named %q", proposal.AllowList.Setting)
	}
	// The line keeps the names that are already there: widening the list is
	// never this product's doing, and nor is narrowing it.
	for _, name := range []string{"nginx.service", "redis.service", "kv-drsvc-ok.service"} {
		if !strings.Contains(proposal.AllowList.Change, name) {
			t.Errorf("the line to change does not carry %s: %q", name, proposal.AllowList.Change)
		}
	}
	// And the screen says up front what would stop it.
	if !refusalNames(proposal.Refusals, "KLOUDVIEW_ALLOWED_SERVICES") {
		t.Fatalf("the proposal does not say the restart would be refused: %+v", proposal.Refusals)
	}

	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"service":"kv-drsvc-ok.service","reason":"it is down"}`,
			domain.BuiltinServiceRestart, engineNode)))
	if code != http.StatusConflict {
		t.Fatalf("a run was allowed for a unit the host refuses: %d %s", code, raw)
	}
	if !strings.Contains(raw, "KLOUDVIEW_ALLOWED_SERVICES") {
		t.Errorf("the refusal does not name the setting: %s", raw)
	}
}

// Unknown is not "no". An agent too old to report its allow list does not
// refuse the run; the proposal says the answer is unknown and the restart
// fails on the agent's own check if it is not allowed.
func TestAnAllowListNobodyReportedDoesNotRefuse(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode(nil, nil, stoppedUnit())

	proposal := f.propose("kv-drsvc-ok.service", "alice")
	if proposal.AllowList.Known {
		t.Fatalf("an agent that said nothing was read as having answered: %+v", proposal.AllowList)
	}
	if refusalNames(proposal.Refusals, "KLOUDVIEW_ALLOWED_SERVICES") {
		t.Fatalf("an unreported allow list refused the run: %+v", proposal.Refusals)
	}
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"service":"kv-drsvc-ok.service","reason":"it is down"}`,
			domain.BuiltinServiceRestart, engineNode)))
	if code != http.StatusCreated {
		t.Fatalf("a run was refused on an allow list nobody reported: %d %s", code, raw)
	}
}

// An agent that reported an empty list said "nothing is allowed", which is an
// answer and does refuse.
func TestAnEmptyAllowListIsAnAnswerAndRefuses(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{}, nil, stoppedUnit())
	proposal := f.propose("kv-drsvc-ok.service", "alice")
	if !proposal.AllowList.Known || proposal.AllowList.Allowed {
		t.Fatalf("an empty list reads %+v", proposal.AllowList)
	}
	if !refusalNames(proposal.Refusals, "KLOUDVIEW_ALLOWED_SERVICES") {
		t.Fatalf("an empty allow list did not refuse: %+v", proposal.Refusals)
	}
}

// A procedure that sends no restart is not held to the allow list: collecting
// evidence touches nothing a list governs.
func TestAProcedureThatRestartsNothingIsNotHeldToTheAllowList(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{}, nil, recoveryUnit{
		name: "kv-drsvc-loop.service", active: "activating", sub: "auto-restart", result: "exit-code",
		unitFileState: "enabled", restarts: restartCount(9),
		activeEnterAt: time.Now().UTC().Format(time.RFC3339), inactiveEnterAt: time.Now().UTC().Format(time.RFC3339),
	})
	proposal := f.propose("kv-drsvc-loop.service", "alice")
	if proposal.Diagnosis.Verdict != domain.DiagnosisCrashLoop {
		t.Fatalf("the verdict is %s: %s", proposal.Diagnosis.Verdict, proposal.Diagnosis.Summary)
	}
	if refusalNames(proposal.Refusals, "KLOUDVIEW_ALLOWED_SERVICES") {
		t.Fatalf("a procedure that restarts nothing was held to the allow list: %+v", proposal.Refusals)
	}
}

func refusalNames(refusals []runRefusal, words string) bool {
	for _, refusal := range refusals {
		if strings.Contains(refusal.Reason, words) {
			return true
		}
	}
	return false
}

// ---- the database warning ----

// Restarting a standby, a server in recovery, or one member of a protection
// group can make a failure worse, and this product cannot read any of the
// three. It says so in so many words.
func TestTheDatabaseWarningSaysWhatItCannotRead(t *testing.T) {
	f := newEngineFixture(t)
	f.memory.PutSite(domain.Site{ID: "site-dr", Name: "Recovery site", Role: domain.SiteRecovery})
	if _, ok := f.memory.AssignSiteNodes("site-dr", []string{engineNode}); !ok {
		t.Fatal("the node could not be put in a site")
	}
	f.reportNode([]string{"postgresql.service"}, nil, recoveryUnit{
		name: "postgresql.service", active: "failed", sub: "failed", result: "exit-code",
		unitFileState: "enabled", restarts: restartCount(0), inactiveEnterAt: "2026-12-29T11:39:25Z",
		database: "postgresql",
	})

	proposal := f.propose("postgresql.service", "alice")
	if proposal.Database == nil {
		t.Fatal("a service running a database carries no warning")
	}
	if proposal.Database.Program != "postgresql" {
		t.Errorf("the warning names the program %q", proposal.Database.Program)
	}
	for _, unknown := range []string{"standby", "in-recovery", "protection-group"} {
		found := false
		for _, said := range proposal.Database.Unknowns {
			if strings.Contains(said, unknown) {
				found = true
			}
		}
		if !found {
			t.Errorf("the warning does not say %s cannot be read: %v", unknown, proposal.Database.Unknowns)
		}
	}
	if proposal.Database.SiteRole != string(domain.SiteRecovery) {
		t.Errorf("the warning says the site role is %q", proposal.Database.SiteRole)
	}
	if proposal.Procedure == nil || proposal.Procedure.ID != domain.BuiltinServiceRestartDatabase {
		t.Fatalf("a database is offered %+v", proposal.Procedure)
	}
	approvals := 0
	for _, step := range proposal.Procedure.Steps {
		if domain.RunStepKind(step) == domain.RunStepApproval {
			approvals++
		}
	}
	if approvals != 2 {
		t.Errorf("the database procedure shows %d approvals", approvals)
	}
}

// ---- requesting a built-in ----

func TestABuiltinWithNoServiceOrAnUnknownIdIsRefusedNamingWhich(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	cases := []struct{ body, names string }{
		{fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"reason":"x"}`, domain.BuiltinServiceRestart, engineNode), "service"},
		{fmt.Sprintf(`{"runbookId":"builtin/nothing","targetIds":[%q],"service":"kv-drsvc-ok.service","reason":"x"}`, engineNode), "builtin/nothing"},
		{fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q,"node-02"],"service":"kv-drsvc-ok.service","reason":"x"}`, domain.BuiltinServiceRestart, engineNode), "one"},
	}
	for _, want := range cases {
		code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "", want.body))
		if code != http.StatusBadRequest {
			t.Errorf("%s -> %d %s", want.body, code, raw)
			continue
		}
		if !strings.Contains(raw, want.names) {
			t.Errorf("the refusal does not name %q: %s", want.names, raw)
		}
	}
}

// The run says what was wrong when it was asked for, and never recomputes it:
// a record that cannot say what was decided on is not a record.
func TestARecoveryRunCarriesWhatWasWrongWhenItWasAskedFor(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	run := f.startBuiltin(domain.BuiltinServiceRestart, "kv-drsvc-ok.service")

	if run.Subject == nil {
		t.Fatal("the run carries no subject")
	}
	if run.Subject.Service != "kv-drsvc-ok.service" || run.Subject.Diagnosis.Verdict != domain.DiagnosisStopped {
		t.Fatalf("the subject is %+v", run.Subject)
	}
	if !run.Subject.AllowList.Allowed {
		t.Error("the subject does not record that the host allows the restart")
	}
	// The service comes back up; the record still says what was wrong.
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, recoveryUnit{
		name: "kv-drsvc-ok.service", active: "active", sub: "running", result: "success",
		unitFileState: "enabled", restarts: restartCount(0), activeEnterAt: time.Now().UTC().Format(time.RFC3339),
	})
	if again := f.read(run.ID); again.Subject == nil || again.Subject.Diagnosis.Verdict != domain.DiagnosisStopped {
		t.Fatalf("the record was recomputed: %+v", again.Subject)
	}
}

// startBuiltin asks for one of the built-in procedures and answers with the run.
func (f *engineFixture) startBuiltin(id, service string) runView {
	f.t.Helper()
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"service":%q,"reason":"the service is down"}`, id, engineNode, service)))
	if code != http.StatusCreated {
		f.t.Fatalf("asking for %s -> %d: %s", id, code, raw)
	}
	return decodeRun(f.t, raw)
}

// The dry run shows every step, because the one approval at the top covers all
// of them and nobody should approve a procedure they have not read.
func TestTheDryRunShowsEveryStepOfABuiltin(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/plan", "alice", "",
		fmt.Sprintf(`{"runbookId":%q,"targetIds":[%q],"service":"kv-drsvc-ok.service"}`, domain.BuiltinServiceRestart, engineNode)))
	if code != http.StatusOK {
		t.Fatalf("the dry run -> %d: %s", code, raw)
	}
	var plan struct {
		RunbookID string        `json:"runbookId"`
		Steps     []runPlanStep `json:"steps"`
	}
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.RunbookID != domain.BuiltinServiceRestart || len(plan.Steps) < 4 {
		t.Fatalf("the dry run shows %s with %d steps", plan.RunbookID, len(plan.Steps))
	}
	last := plan.Steps[len(plan.Steps)-1]
	if !strings.Contains(last.Checks, "kv-drsvc-ok.service") || !strings.Contains(last.Checks, "60") {
		t.Errorf("the last step reads as %q", last.Checks)
	}
}

// ---- a recovery, start to finish ----

// approve records a decision as somebody other than the requester.
func (f *engineFixture) approve(runID string) {
	f.t.Helper()
	if code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbook-runs/"+runID+"/approve", "bob", "",
		`{"reason":"the service is down and this is the written procedure"}`)); code != http.StatusOK {
		f.t.Fatalf("approving -> %d %s", code, raw)
	}
}

// upFor reports the unit active, having entered active the given span before
// the node collected the report.
func (f *engineFixture) upFor(unit string, span time.Duration) {
	f.t.Helper()
	f.reportNode([]string{unit}, nil, recoveryUnit{
		name: unit, active: "active", sub: "running", result: "success", unitFileState: "enabled",
		restarts: restartCount(0), activeEnterAt: time.Now().UTC().Add(-span).Format(time.RFC3339),
	})
}

func TestARestartThatWorksAndStaysUpProvesTheServiceIsBack(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	run := f.startBuiltin(domain.BuiltinServiceRestart, "kv-drsvc-ok.service")
	f.approve(run.ID)
	f.driveToRestart(run)
	// The node says it is up, and has been up longer than the watch asks for.
	f.upFor("kv-drsvc-ok.service", 5*time.Minute)
	f.server.advanceRun(t.Context(), run.ID)

	final := f.read(run.ID)
	if final.Status != domain.RunSucceeded {
		t.Fatalf("the run is %s; the steps are %s", final.Status, stepSummary(final))
	}
}

func TestARestartThatFailsHandsOverWithWhatTheNodeSaid(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	run := f.startBuiltin(domain.BuiltinServiceRestart, "kv-drsvc-ok.service")
	f.approve(run.ID)
	f.answerNamed(run, "logs.capture", "succeeded", "Dec 29 11:39:36 node kv-drsvc-ok: stopped", "")
	f.answerNamed(run, "service.restart", "failed", "", "Job for kv-drsvc-ok.service failed")

	final := f.read(run.ID)
	if final.Status != domain.RunNeedsPerson {
		t.Fatalf("a failed restart left the run %s: %s", final.Status, stepSummary(final))
	}
	if !strings.Contains(stepSummary(final), "failed") {
		t.Errorf("the record does not say what the node said: %s", stepSummary(final))
	}
}

// The case the watch exists for: the restart works, the service comes up, and
// it dies again inside the watch. The wait runs out and the run hands over
// rather than reporting a recovery that did not hold.
func TestARestartThatWorksAndDiesAgainRunsOutTheWatchAndHandsOver(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	run := f.startBuiltin(domain.BuiltinServiceRestart, "kv-drsvc-ok.service")
	f.approve(run.ID)
	f.driveToRestart(run)
	// It came up two seconds ago, which is what a service that bounced looks
	// like: the watch wants a minute of it.
	f.upFor("kv-drsvc-ok.service", 2*time.Second)
	f.server.advanceRun(t.Context(), run.ID)

	waiting := f.read(run.ID)
	if waiting.Status != domain.RunWaiting {
		t.Fatalf("the run is %s rather than waiting out the watch: %s", waiting.Status, stepSummary(waiting))
	}
	watch := waiting.Steps[waiting.Cursor]
	if !strings.Contains(watch.Evidence, "60") {
		t.Errorf("the step does not say how long it wants: %q", watch.Evidence)
	}
	// The watch runs out while the service is still bouncing.
	f.expireStep(run.ID, waiting.Cursor)
	final := f.read(run.ID)
	if final.Status != domain.RunNeedsPerson {
		t.Fatalf("the run is %s after the watch ran out: %s", final.Status, stepSummary(final))
	}
	if final.Status == domain.RunSucceeded {
		t.Fatal("a recovery that did not hold was reported as a success")
	}
}

// driveToRestart answers the log capture and the restart, and reports the
// service up, which is how every recovery reaches its watch.
func (f *engineFixture) driveToRestart(run runView) {
	f.t.Helper()
	f.answerNamed(run, "logs.capture", "succeeded", "Dec 29 11:39:36 node kv-drsvc-ok: stopped", "")
	f.answerNamed(run, "service.restart", "succeeded", "Active: active (running)", "")
}

// answerNamed reports a result for the step that sends one operation, as the
// node's agent does.
func (f *engineFixture) answerNamed(run runView, operation, status, result, failure string) {
	f.t.Helper()
	current := f.read(run.ID)
	for index, step := range current.Steps {
		if step.Operation == operation {
			f.answer(run, index, status, result, failure)
			return
		}
	}
	f.t.Fatalf("no step sends %s: %s", operation, stepSummary(current))
}

func stepSummary(run runView) string {
	parts := make([]string, 0, len(run.Steps))
	for _, step := range run.Steps {
		parts = append(parts, fmt.Sprintf("%d:%s/%s(%s)", step.Index, step.Kind, step.Status, step.Evidence))
	}
	return strings.Join(parts, " ")
}

// ---- permissions ----

// A record names every node the run touched, so it is answered only to a
// reader who may read all of them.
func TestTheProposalNeedsTheServicesReadGrant(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	engine := f.server.access
	role := engine.PutRole(access.Role{ID: "nothing", Name: "Nothing", Permissions: []access.Permission{{Resource: "alerts", Action: "read"}}})
	engine.PutBinding(access.Binding{ID: "b-nothing", SubjectID: "erin", RoleID: role.ID, ScopeID: "scope-global"})
	if code, raw := send(f.handler, asSubject(http.MethodGet,
		"/api/v1/resources/"+engineNode+"/service-recovery?service=kv-drsvc-ok.service", "erin", "", "")); code != http.StatusForbidden {
		t.Errorf("a reader with no services grant read the proposal: %d %s", code, raw)
	}
}

// A capped allow list cannot be made to grow the server's answer without end.
func TestTheReportedAllowListIsBounded(t *testing.T) {
	f := newEngineFixture(t)
	names := make([]string, 0, 200)
	for index := range 200 {
		names = append(names, fmt.Sprintf("unit-%d.service", index))
	}
	f.reportNode(names, nil, stoppedUnit())
	proposal := f.propose("kv-drsvc-ok.service", "alice")
	if len(proposal.AllowList.Current) > allowedServicesLimit {
		t.Fatalf("the allow list came back with %d names, past the cap of %d", len(proposal.AllowList.Current), allowedServicesLimit)
	}
}

// ---- the plain words a wait shows ----

func TestTheWatchReadsAsPlainWordsInTheStepList(t *testing.T) {
	words := conditionWords(&domain.RunCondition{Fact: domain.FactServiceActiveFor, Unit: "nginx", ForSeconds: 60})
	if !strings.Contains(words, "nginx.service") || !strings.Contains(words, "60") {
		t.Fatalf("the watch reads as %q", words)
	}
}

// ---- the watch across two clocks ----

// skewBy makes the product measure this node's clock as off from the server's
// by the given amount, the way it already does: from the timestamp on a metric
// sample against the moment it arrived.
func (f *engineFixture) skewBy(offset time.Duration) {
	f.t.Helper()
	f.reportMetric(f.beat().FactsToken, time.Now().UTC().Add(offset), `"cpu":4,"memory":4,"disk":4`)
}

// A node whose clock has drifted backwards reports a start time earlier than it
// was, which makes a span measured across the two clocks look longer than it
// was. Without a correction a 60-second watch would pass on the first reading
// after a restart, and the product would certify a recovery of a service that
// had been up for no time at all. This is the "works and dies again" case
// arriving through a clock rather than through a second failure.
func TestANodeReportedBehindTheServerDoesNotPassTheWatchEarly(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	run := f.startBuiltin(domain.BuiltinServiceRestart, "kv-drsvc-ok.service")
	f.approve(run.ID)
	f.driveToRestart(run)
	f.skewBy(-90 * time.Second)
	// 90 seconds of raw span, every second of it the clock's: in the node's own
	// terms the unit came up the instant the report was collected.
	f.upFor("kv-drsvc-ok.service", 90*time.Second)
	f.server.advanceRun(t.Context(), run.ID)

	final := f.read(run.ID)
	if final.Status == domain.RunSucceeded {
		t.Fatalf("a node 90s behind proved a recovery that had not happened; the steps are %s", stepSummary(final))
	}
	watch := final.Steps[len(final.Steps)-1]
	if watch.Status != domain.RunStepRunning {
		t.Fatalf("the watch is %s rather than still waiting: %s", watch.Status, watch.Evidence)
	}
	if !strings.Contains(watch.Evidence, "1m30s") {
		t.Errorf("the evidence does not name the offset it took off: %q", watch.Evidence)
	}
}

// A node that has sent no metric samples has no measured offset. Refusing
// there would mean such a node could never finish a watch, so the span rests on
// its own clock and the record says so rather than implying it was checked.
func TestANodeWithNoMeasuredOffsetStillFinishesItsWatch(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	run := f.startBuiltin(domain.BuiltinServiceRestart, "kv-drsvc-ok.service")
	f.approve(run.ID)
	f.driveToRestart(run)
	f.upFor("kv-drsvc-ok.service", 5*time.Minute)
	f.server.advanceRun(t.Context(), run.ID)

	final := f.read(run.ID)
	if final.Status != domain.RunSucceeded {
		t.Fatalf("the run is %s; the steps are %s", final.Status, stepSummary(final))
	}
	watch := final.Steps[len(final.Steps)-1]
	if !strings.Contains(watch.Evidence, "no offset has been measured") {
		t.Errorf("the record does not say the span rests on the node's own clock: %q", watch.Evidence)
	}
}

// The other half of the oneshot story, and the one an operator walks into. The
// dependency procedure's whole output is "recover kv-prep.service first". So
// the operator asks about kv-prep.service -- and before this, the product said
// it did not know whether that unit was stopped or had never been installed,
// and offered no procedure. The recovery path dead-ended at the exact point it
// hands over, and the two screens contradicted each other: one named the unit
// as failed, the other said the node does not list it.
//
// The node lists it. It is only the services model that leaves it out, and
// "not a service this product recovers" is not the same claim as "the node
// does not have it". A subject is read from the node's list the same way a
// dependency is.
func TestTheUnitADependencyProcedureSendsYouToCanItselfBeDiagnosed(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-dep.service", "kv-drsvc-base.service"}, []string{"/"},
		recoveryUnit{
			name: "kv-drsvc-dep.service", active: "inactive", sub: "dead", result: "success",
			unitFileState: "enabled", restarts: restartCount(0),
			dependsOn: []string{"kv-drsvc-base.service"},
		},
		recoveryUnit{
			name: "kv-drsvc-base.service", active: "failed", sub: "failed",
			undescribed: true,
		},
	)
	// What the operator is told to do first.
	blocked := f.propose("kv-drsvc-dep.service", "alice")
	if blocked.RecoverFirst != "kv-drsvc-base.service" {
		t.Fatalf("the proposal sends the operator to %q", blocked.RecoverFirst)
	}

	// And what they get when they follow it.
	first := f.propose(blocked.RecoverFirst, "alice")
	if first.Diagnosis.Verdict != domain.DiagnosisFailed {
		t.Fatalf("the unit the operator was sent to is diagnosed %s: %s",
			first.Diagnosis.Verdict, first.Diagnosis.Summary)
	}
	if first.Procedure == nil {
		t.Fatal("no procedure is offered for the unit the operator was sent to recover")
	}
	// The two screens agree about the same unit on the same report.
	for _, dependency := range blocked.Diagnosis.Dependencies {
		if dependency.Name == "kv-drsvc-base.service" && dependency.State != string(first.Diagnosis.Verdict) {
			t.Errorf("as a dependency it is %q and on its own page it is %q",
				dependency.State, first.Diagnosis.Verdict)
		}
	}
}

// A recovery captures a log on the operator's behalf, every time, and the
// captured text is held aside and served by GET /operations/{id}/report. That
// route returned it exactly as the node produced it.
//
// The product's policy, stated where the masking lives, is that lines are kept
// raw in store and "masked on the way out instead, for every reader without the
// raw grant". This is a way out. It checked operations:read and target scope,
// and never asked about logs:read-raw, so a reader who may not see an unmasked
// line in the log page saw one here -- and before service recovery nobody
// reached it without deliberately asking for a log read, while now every run
// produces one.
func TestACapturedLogIsMaskedForAReaderWithoutTheRawGrant(t *testing.T) {
	f := newEngineFixture(t)
	const secret = "sshd: password=hunter2 for admin"
	operation := f.memory.PutOperation(domain.Operation{
		ID: "op-capture", Type: "logs.capture", Status: "running", TargetIDs: []string{engineNode},
	})
	if _, ok := f.memory.CompleteOperation(operation.ID, engineNode, "succeeded", secret+"\n", ""); !ok {
		t.Fatal("the capture would not complete, so this test reads nothing")
	}
	// A reader who may read operations on this node and nothing else.
	engine := f.server.access
	role := engine.PutRole(access.Role{ID: "ops-only", Name: "Operations only", Permissions: []access.Permission{
		{Resource: "operations", Action: "read"}, {Resource: "resources", Action: "read"},
	}})
	engine.PutBinding(access.Binding{ID: "b-ops-only", SubjectID: "erin", RoleID: role.ID, ScopeID: "scope-global"})

	code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/operations/op-capture/report", "erin", "", ""))
	if code != http.StatusOK {
		t.Fatalf("the report -> %d: %s", code, raw)
	}
	if strings.Contains(raw, "hunter2") {
		t.Errorf("a reader without logs:read-raw was served the credential: %s", raw)
	}
	if !strings.Contains(raw, "[REDACTED]") {
		t.Errorf("the line was neither masked nor withheld: %s", raw)
	}
	// The line is still useful: who and what, which is what attributes a
	// failure to someone, is deliberately left intact.
	if !strings.Contains(raw, "for admin") {
		t.Errorf("masking took the rest of the line with it: %s", raw)
	}

	// And an administrator still reads it as the node produced it, or an
	// investigation is missing the one value it needed.
	code, raw = send(f.handler, asSubject(http.MethodGet, "/api/v1/operations/op-capture/report", "alice", "", ""))
	if code != http.StatusOK {
		t.Fatalf("the report for an administrator -> %d: %s", code, raw)
	}
	if !strings.Contains(raw, "hunter2") {
		t.Errorf("a reader with the raw grant lost the value: %s", raw)
	}
}

// Scope asked that each built-in be "an ordinary engine runbook an operator can
// read in full before approving, copy and adapt". Copying means storing it as a
// runbook of their own, and every built-in captures the service's logs before it
// touches anything, so this is what decides whether the copy is possible at all.
//
// The three operations a stored action step allowed are the ones a runbook has
// had since before the engine existed, when logs.capture was not a step
// anybody could write. It is a read, not a change: it alters nothing on the
// node, every parameter it takes is a closed vocabulary or a bounded number,
// the agent reads only the fixed sources in its own allow list, and its output
// is masked on the way out for a reader without the raw grant. A stored
// runbook may already hold service.restart, which is strictly more than this.
// Allowing a restart while refusing a read was backwards.
func TestEveryBuiltinCanBeStoredAsARunbookOfYourOwn(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	for _, id := range domain.BuiltinRunbooks() {
		runbook, err := domain.BuiltinRunbook(id, domain.BuiltinInput{Service: "nginx.service", Now: now})
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		// Stored as a copy is stored at the risk the built-in declares, which
		// is what a restart step needs to be allowed at all.
		for index, step := range runbook.Steps {
			if err := validateRunbookStep(runbook, step); err != nil {
				t.Errorf("%s step %d (%s) cannot be stored: %v", id, index, step.Name, err)
			}
		}
	}
}

// The copy goes through the route, not only the validator, because that is what
// the console's button posts to.
func TestARecoveryProcedureCopiedToARunbookIsAccepted(t *testing.T) {
	f := newEngineFixture(t)
	runbook, err := domain.BuiltinRunbook(domain.BuiltinServiceRestart,
		domain.BuiltinInput{Service: "nginx.service", Now: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{
		"name": "Recover nginx, adapted", "risk": runbook.Risk, "steps": runbook.Steps,
	})
	if err != nil {
		t.Fatal(err)
	}
	code, raw := send(f.handler, asSubject(http.MethodPost, "/api/v1/runbooks", "alice", "", string(body)))
	if code != http.StatusCreated {
		t.Fatalf("copying a recovery procedure -> %d: %s", code, raw)
	}
}
