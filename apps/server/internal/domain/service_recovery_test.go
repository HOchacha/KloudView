package domain

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// The built-in procedures as an approver reads them: the steps in order, what
// each one does, and what the whole thing is allowed to send to a host.

func builtin(t *testing.T, id string, input BuiltinInput) Runbook {
	t.Helper()
	if input.Service == "" {
		input.Service = "nginx.service"
	}
	if input.Now.IsZero() {
		input.Now = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	}
	runbook, err := BuiltinRunbook(id, input)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	return runbook
}

func stepKinds(runbook Runbook) []string {
	kinds := make([]string, 0, len(runbook.Steps))
	for _, step := range runbook.Steps {
		kinds = append(kinds, RunStepKind(step))
	}
	return kinds
}

// countKind is how many steps of one kind a procedure holds.
func countKind(kinds []string, kind string) int {
	count := 0
	for _, each := range kinds {
		if each == kind {
			count++
		}
	}
	return count
}

func stepOperations(runbook Runbook) []string {
	operations := []string{}
	for _, step := range runbook.Steps {
		if RunStepKind(step) == RunStepAction && step.Operation != "" {
			operations = append(operations, step.Operation)
		}
		if step.UndoOperation != "" {
			operations = append(operations, step.UndoOperation)
		}
	}
	return operations
}

// One approval, at the top, covering the whole procedure: log collection,
// restart and a proven check all follow from it.
func TestTheRestartProcedureAsksForOneApprovalBeforeAnythingElse(t *testing.T) {
	runbook := builtin(t, BuiltinServiceRestart, BuiltinInput{})
	kinds := stepKinds(runbook)
	if kinds[0] != RunStepApproval {
		t.Fatalf("the first step is %s, not an approval: %v", kinds[0], kinds)
	}
	if count := countKind(kinds, RunStepApproval); count != 1 {
		t.Fatalf("the procedure asks for %d approvals; one approval covers the whole recovery", count)
	}
	// The evidence is collected before the fix, which is the whole point.
	capture, restart := -1, -1
	for index, step := range runbook.Steps {
		switch step.Operation {
		case "logs.capture":
			capture = index
		case "service.restart":
			restart = index
		}
	}
	if capture < 0 || restart < 0 || capture > restart {
		t.Fatalf("the log capture is at %d and the restart at %d; evidence is collected before the fix", capture, restart)
	}
}

// The last wait is what "it stayed up" means. A service that started and died
// again has a newer activeEnterAt, so the condition goes false, the wait runs
// out, and the run hands over.
func TestTheRestartProcedureProvesTheServiceStayedUp(t *testing.T) {
	runbook := builtin(t, BuiltinServiceRestart, BuiltinInput{Service: "nginx.service"})
	last := runbook.Steps[len(runbook.Steps)-1]
	if RunStepKind(last) != RunStepWait || last.Condition == nil || last.Condition.Fact != FactServiceActiveFor {
		t.Fatalf("the procedure does not end by proving the service stayed up: %+v", last)
	}
	if last.Condition.ForSeconds != DefaultServiceWatchSeconds {
		t.Errorf("the watch is %ds, expected the default of %d", last.Condition.ForSeconds, DefaultServiceWatchSeconds)
	}
	// The step has to outlast the watch it is waiting for, or it times out
	// before the watch can ever hold.
	if last.TimeoutSeconds <= DefaultServiceWatchSeconds {
		t.Errorf("the step's %ds limit is not longer than the %ds it waits for", last.TimeoutSeconds, DefaultServiceWatchSeconds)
	}
	if OnFailureHandover != RunStepFailurePolicy(last) {
		t.Errorf("the watch does not hand over when it runs out: %s", RunStepFailurePolicy(last))
	}
}

// Every step after the approval hands over rather than carrying on, so a
// recovery never continues past something that went wrong.
func TestNoStepOfAnyBuiltinCarriesOnPastAFailure(t *testing.T) {
	for _, id := range BuiltinRunbooks() {
		runbook := builtin(t, id, BuiltinInput{Dependencies: []DependencyState{{Kind: "service", Name: "postgresql.service", Down: true}}})
		for _, step := range runbook.Steps {
			switch RunStepFailurePolicy(step) {
			case OnFailureHandover, OnFailureStop:
			default:
				t.Errorf("%s step %q is %s", id, step.Name, RunStepFailurePolicy(step))
			}
		}
	}
}

// Nothing a built-in sends can change a host except the restart the engine
// already has, and only two procedures send even that.
func TestNoBuiltinSendsAnythingButTheActionsTheEngineAlreadyHas(t *testing.T) {
	restarting := []string{}
	for _, id := range BuiltinRunbooks() {
		runbook := builtin(t, id, BuiltinInput{Dependencies: []DependencyState{{Kind: "service", Name: "postgresql.service", Down: true}}})
		for _, operation := range stepOperations(runbook) {
			if !RunbookActionAllowed(operation) {
				t.Fatalf("%s sends %s, which is not an action the engine runs", id, operation)
			}
			if operation != "logs.capture" && operation != "service.restart" {
				t.Errorf("%s sends %s; a recovery sends only a log capture and a restart", id, operation)
			}
			if operation == "service.restart" && !slices.Contains(restarting, id) {
				restarting = append(restarting, id)
			}
		}
		for _, step := range runbook.Steps {
			if step.Operation == "" {
				continue
			}
			if err := CheckActionParameters(step.Operation, step.Parameters); err != nil {
				t.Errorf("%s step %q: %v", id, step.Name, err)
			}
		}
	}
	slices.Sort(restarting)
	want := []string{BuiltinServiceRestart, BuiltinServiceRestartDatabase}
	slices.Sort(want)
	if !slices.Equal(restarting, want) {
		t.Fatalf("the procedures that restart something are %v, expected %v", restarting, want)
	}
}

// The crash-loop procedure collects the evidence and hands over. Restarting a
// service systemd is already restarting is the one thing it must never do.
func TestTheCrashLoopProcedureNeverRestartsAnything(t *testing.T) {
	runbook := builtin(t, BuiltinServiceCrashLoop, BuiltinInput{})
	for _, operation := range stepOperations(runbook) {
		if operation == "service.restart" {
			t.Fatal("the crash-loop procedure restarts the service")
		}
	}
	last := runbook.Steps[len(runbook.Steps)-1]
	if RunStepKind(last) != RunStepVerify || last.Condition == nil || last.Condition.Fact != FactServiceState {
		t.Fatalf("the procedure does not end by checking the service: %+v", last)
	}
	if RunStepFailurePolicy(last) != OnFailureHandover {
		t.Error("the last step does not hand over, so the evidence would not reach a person")
	}
}

// Every built-in is the same answer: a crash loop is never restarted, whichever
// procedure an operator reaches for.
func TestACrashLoopIsNeverOfferedAProcedureThatRestartsAnything(t *testing.T) {
	id := BuiltinForVerdict(DiagnosisCrashLoop, false)
	if id != BuiltinServiceCrashLoop {
		t.Fatalf("a crash loop is offered %s", id)
	}
	if database := BuiltinForVerdict(DiagnosisCrashLoop, true); database != BuiltinServiceCrashLoop {
		t.Fatalf("a crash-looping database is offered %s", database)
	}
	for _, operation := range stepOperations(builtin(t, id, BuiltinInput{})) {
		if operation == "service.restart" {
			t.Fatal("the procedure offered for a crash loop restarts the service")
		}
	}
}

// The dependency procedure names what to recover first and does not touch the
// service that is waiting.
func TestTheDependencyProcedureDoesNotRestartTheServiceThatWaits(t *testing.T) {
	runbook := builtin(t, BuiltinServiceDependency, BuiltinInput{
		Service: "app.service",
		Dependencies: []DependencyState{
			{Kind: "service", Name: "postgresql.service", State: string(ServiceFailed), Down: true},
			{Kind: "service", Name: "api.service", State: string(ServiceInactive), Down: true},
		},
	})
	if slices.Contains(stepOperations(runbook), "service.restart") {
		t.Fatal("the dependency procedure restarts something")
	}
	checked := []string{}
	for _, step := range runbook.Steps {
		if step.Condition != nil && step.Condition.Fact == FactServiceState {
			checked = append(checked, step.Condition.Unit)
		}
	}
	want := []string{"postgresql.service", "api.service"}
	if !slices.Equal(checked, want) {
		t.Fatalf("the dependencies are checked in the order %v, expected %v", checked, want)
	}
	if slices.Contains(checked, "app.service") {
		t.Error("the procedure checks the service that is waiting")
	}
}

// Four checks and a sentence beats twenty steps nobody reads.
func TestTheDependencyProcedureNamesAtMostFourAndSaysHowManyAreLeftOut(t *testing.T) {
	dependencies := []DependencyState{}
	for index := range 9 {
		dependencies = append(dependencies, DependencyState{Kind: "service", Name: string(rune('a'+index)) + ".service", Down: true})
	}
	runbook := builtin(t, BuiltinServiceDependency, BuiltinInput{Dependencies: dependencies})
	checks := 0
	for _, step := range runbook.Steps {
		if step.Condition != nil && step.Condition.Fact == FactServiceState {
			checks++
		}
	}
	if checks != MaxBuiltinDependencies {
		t.Fatalf("the procedure checks %d dependencies, expected %d", checks, MaxBuiltinDependencies)
	}
	if left := BuiltinDependenciesLeftOut(dependencies); left != len(dependencies)-MaxBuiltinDependencies {
		t.Errorf("%d dependencies are said to be left out, expected %d", left, len(dependencies)-MaxBuiltinDependencies)
	}
}

// A mount cannot be checked by any fact the engine reads, so the procedure
// does not pretend to check one.
func TestAMountDependencyIsNamedRatherThanCheckedByAStepThatCouldNotRead(t *testing.T) {
	runbook := builtin(t, BuiltinServiceDependency, BuiltinInput{Dependencies: []DependencyState{
		{Kind: "mount", Name: "/var/lib/app", State: DependencyStateNotMounted, Down: true},
		{Kind: "service", Name: "postgresql.service", Down: true},
	}})
	for _, step := range runbook.Steps {
		if step.Condition != nil && step.Condition.Unit == "/var/lib/app" {
			t.Fatal("a mount was turned into a service check, which would read absent for ever")
		}
	}
}

// Restarting a database is the one restart that gets a second look, at the
// moment it matters: immediately before the restart itself.
func TestTheDatabaseProcedureAsksASecondTimeRightBeforeTheRestart(t *testing.T) {
	runbook := builtin(t, BuiltinServiceRestartDatabase, BuiltinInput{Service: "postgresql.service"})
	kinds := stepKinds(runbook)
	if count := countKind(kinds, RunStepApproval); count != 2 {
		t.Fatalf("the database procedure asks for %d approvals, expected 2: %v", count, kinds)
	}
	for index, step := range runbook.Steps {
		if step.Operation != "service.restart" {
			continue
		}
		if index == 0 || RunStepKind(runbook.Steps[index-1]) != RunStepApproval {
			t.Fatalf("the step before the restart is %s, not an approval", kinds[max(index-1, 0)])
		}
		return
	}
	t.Fatal("the database procedure does not restart anything")
}

// The database variant is the restart procedure with one step added, not a
// second procedure that could drift from it.
func TestTheDatabaseProcedureIsTheRestartProcedurePlusOneStep(t *testing.T) {
	plain := builtin(t, BuiltinServiceRestart, BuiltinInput{Service: "postgresql.service"})
	database := builtin(t, BuiltinServiceRestartDatabase, BuiltinInput{Service: "postgresql.service"})
	if len(database.Steps) != len(plain.Steps)+1 {
		t.Fatalf("the database procedure has %d steps and the restart procedure %d", len(database.Steps), len(plain.Steps))
	}
}

// A health check an operator chose decides whether the procedure waits for a
// port, because waiting for a port nobody declared would wait for ever.
func TestAPortIsOnlyCheckedWhenAHealthCheckNamesOne(t *testing.T) {
	without := builtin(t, BuiltinServiceRestart, BuiltinInput{HealthCheck: HealthCheckUnitActive})
	for _, step := range without.Steps {
		if step.Condition != nil && step.Condition.Fact == FactPortListening {
			t.Fatal("a port is checked on a service nobody declared a port for")
		}
	}
	with := builtin(t, BuiltinServiceRestart, BuiltinInput{HealthCheck: HealthCheckListenPort, Port: 5432})
	found := false
	for _, step := range with.Steps {
		if step.Condition != nil && step.Condition.Fact == FactPortListening {
			found = true
			if step.Condition.Port != 5432 {
				t.Errorf("the check names port %d", step.Condition.Port)
			}
		}
	}
	if !found {
		t.Fatal("a declared port is not checked")
	}
}

// Every built-in carries the one version, so an approval binds to it.
func TestEveryBuiltinCarriesTheOneVersion(t *testing.T) {
	for _, id := range BuiltinRunbooks() {
		runbook := builtin(t, id, BuiltinInput{})
		if RunbookVersion(runbook) != BuiltinRunbookVersion {
			t.Errorf("%s is version %d, expected %d", id, RunbookVersion(runbook), BuiltinRunbookVersion)
		}
		if runbook.ID != id {
			t.Errorf("%s answers with the id %s", id, runbook.ID)
		}
		if !strings.HasPrefix(runbook.ID, BuiltinPrefix) {
			t.Errorf("%s does not carry the built-in prefix", runbook.ID)
		}
		if strings.TrimSpace(runbook.Name) == "" {
			t.Errorf("%s has no name an approver would read", id)
		}
	}
}

func TestAnUnknownBuiltinIsRefusedRatherThanAnsweredWithAnEmptyProcedure(t *testing.T) {
	if _, err := BuiltinRunbook("builtin/whatever", BuiltinInput{Service: "nginx.service"}); err == nil {
		t.Fatal("an id nobody wrote was answered with a procedure")
	}
	if _, err := BuiltinRunbook(BuiltinServiceRestart, BuiltinInput{}); err == nil {
		t.Fatal("a procedure was built for no service at all")
	}
}

// Which procedure fits which verdict, including the two that get none.
func TestARunningOrUnknownServiceIsOfferedNoProcedure(t *testing.T) {
	for _, verdict := range []ServiceDiagnosis{DiagnosisRunning, DiagnosisUnknown} {
		if id := BuiltinForVerdict(verdict, false); id != "" {
			t.Errorf("%s is offered %s", verdict, id)
		}
	}
	for verdict, want := range map[ServiceDiagnosis]string{
		DiagnosisStopped:           BuiltinServiceRestart,
		DiagnosisFailed:            BuiltinServiceRestart,
		DiagnosisCrashLoop:         BuiltinServiceCrashLoop,
		DiagnosisDependencyDown:    BuiltinServiceDependency,
		DiagnosisResourceExhausted: BuiltinServiceResource,
	} {
		if id := BuiltinForVerdict(verdict, false); id != want {
			t.Errorf("%s is offered %s, expected %s", verdict, id, want)
		}
	}
	if id := BuiltinForVerdict(DiagnosisFailed, true); id != BuiltinServiceRestartDatabase {
		t.Errorf("a failed database is offered %s", id)
	}
}

// The resource procedure collects and stops. There is no clean-up action in
// this product, so it does not pretend to have one.
func TestTheResourceProcedureCollectsAndStops(t *testing.T) {
	runbook := builtin(t, BuiltinServiceResource, BuiltinInput{})
	if slices.Contains(stepOperations(runbook), "service.restart") {
		t.Fatal("the resource procedure restarts the service")
	}
	last := runbook.Steps[len(runbook.Steps)-1]
	if last.Condition == nil || last.Condition.Fact != FactMetricThreshold || last.Condition.Compare != CompareBelow {
		t.Fatalf("the procedure does not end by checking the reading is back below its limit: %+v", last.Condition)
	}
}

// A dependency the product never observes gets no check. Every real service
// requires at least one target -- sysinit.target, network.target, basic.target
// -- and a target is not a service: the agent lists units with --type=service,
// so a target's state is never reported and reads as unknown.
//
// A check on one cannot pass. The engine resolves a condition's unit through
// ServiceUnitName, which appends .service to a name that lacks it, so a check
// on sysinit.target asks after sysinit.target.service: a unit that does not
// exist on any host. Measured on a live run, that failed the step and stopped
// the recovery at the dependency gate, before the restart, on a service whose
// dependencies were all fine. Every real service would have hit it.
//
// So a dependency is checked when the product read its state and skipped when
// it did not. An unread dependency is still named in the diagnosis an operator
// approves from, which is where "nobody could read this one" belongs -- a step
// that cannot pass is not a way of saying it.
func TestADependencyNobodyCouldReadGetsNoCheck(t *testing.T) {
	steps := dependencyChecks([]DependencyState{
		{Kind: "service", Name: "sysinit.target", State: DependencyStateUnknown},
		{Kind: "service", Name: "postgresql.service", State: string(ServiceActive)},
		{Kind: "service", Name: "kv-prep.service", State: string(ServiceFailed), Down: true},
		{Kind: "mount", Name: "/var/lib/pgsql", State: DependencyStateUnknown},
	})
	checked := []string{}
	for _, step := range steps {
		if step.Condition == nil {
			t.Fatalf("step %q checks nothing", step.Name)
		}
		checked = append(checked, step.Condition.Unit)
	}
	// The one that is up is still checked: a dependency can fail between the
	// proposal an operator read and the restart reaching the host, and that is
	// what re-reading it before touching anything is for.
	want := []string{"postgresql.service", "kv-prep.service"}
	if !slices.Equal(checked, want) {
		t.Fatalf("the procedure checks %v, want %v", checked, want)
	}
}
