package domain

import (
	"fmt"
	"slices"
	"strconv"
	"time"
)

// The built-in procedures: the written recoveries this product ships with, one
// per verdict. Each is an ordinary engine runbook -- the same []RunbookStep the
// engine already carries out, with no step kind and no action the engine does
// not already have -- so there is one engine and these are input to it.
//
// A built-in is never stored in the runbook table. The run copies the procedure
// into itself and that copy is what it carries out, so nothing needs a row and
// nothing an operator edits can change what a built-in does. "Copy and adapt"
// is POST /api/v1/runbooks with the steps the proposal returned, which makes an
// ordinary runbook they own.

// BuiltinRunbookVersion is the version every built-in carries. It is bumped
// when any of them changes, and an approval binds to it together with the
// fingerprint of the steps, so a procedure edited between the dry run and the
// approval is approved again rather than run.
const BuiltinRunbookVersion = 1

// BuiltinPrefix marks a procedure id that comes from this file rather than from
// the runbook table.
const BuiltinPrefix = "builtin/"

const (
	BuiltinServiceRestart         = "builtin/service-restart"
	BuiltinServiceRestartDatabase = "builtin/service-restart-database"
	BuiltinServiceCrashLoop       = "builtin/service-crash-loop"
	BuiltinServiceDependency      = "builtin/service-dependency"
	BuiltinServiceResource        = "builtin/service-resource"
)

// DefaultServiceWatchSeconds is how long a recovered service has to stay up
// before the product will say it is back. systemd's default RestartSec is
// 100 ms and its start-limit window is 10 seconds, so a service that dies on
// its own and gets restarted does it well inside a minute; a minute is six of
// those windows and is short enough that an operator under pressure will wait
// it out.
const DefaultServiceWatchSeconds = 60

// MaxBuiltinDependencies caps how many dependency checks a procedure carries.
// More than four and nobody reads the procedure, so it names the first four
// and the proposal says how many were left out: four checks and a sentence
// beats twenty steps an approver skims.
const MaxBuiltinDependencies = 4

// serviceWatchGraceSeconds is how much longer than the watch itself the
// waiting step is given. The step has to outlast the span it is waiting for or
// it can never hold, and the extra two minutes covers the node's report
// arriving and the engine reading it.
const serviceWatchGraceSeconds = 120

// logCaptureWindows are how far back each procedure's capture reaches. A crash
// loop needs a longer window and more lines than a single stop, because what
// matters is the pattern over several attempts rather than one exit.
const (
	recoveryLogMinutes  = 30
	crashLoopLogMinutes = 60
	recoveryLogLines    = 200
	crashLoopLogLines   = 500
)

// BuiltinInput is what a built-in is filled in for.
type BuiltinInput struct {
	// Service is the unit, as ServiceUnitName writes it.
	Service string
	// Port is the health check's port, zero for none.
	Port int
	// HealthCheck is ServiceHealthCheck.EffectiveType().
	HealthCheck string
	// Dependencies are the required services and mounts, in the order they
	// have to come back in.
	Dependencies []DependencyState
	// WatchSeconds is how long the service has to stay up. Zero takes
	// DefaultServiceWatchSeconds.
	WatchSeconds int
	// Now is the server's clock, which the log capture's window is counted
	// back from. It is here rather than read inside so the procedure stays a
	// pure function of its input and a dry run and a request can be compared.
	Now time.Time
}

func (i BuiltinInput) watchSeconds() int {
	if i.WatchSeconds > 0 {
		return i.WatchSeconds
	}
	return DefaultServiceWatchSeconds
}

// BuiltinRunbooks lists every built-in, for the catalogue the console reads.
func BuiltinRunbooks() []string {
	return []string{
		BuiltinServiceRestart, BuiltinServiceRestartDatabase,
		BuiltinServiceCrashLoop, BuiltinServiceDependency, BuiltinServiceResource,
	}
}

// BuiltinForVerdict is the procedure that fits a verdict, and the empty string
// when none does. A running service needs nothing done to it and an unknown one
// needs facts rather than an action, so both are offered nothing and the
// proposal says why.
func BuiltinForVerdict(verdict ServiceDiagnosis, database bool) string {
	switch verdict {
	case DiagnosisStopped, DiagnosisFailed:
		if database {
			return BuiltinServiceRestartDatabase
		}
		return BuiltinServiceRestart
	case DiagnosisCrashLoop:
		// A database that is crash-looping is still a crash loop. Restarting
		// it is the one thing that must not happen, database or not.
		return BuiltinServiceCrashLoop
	case DiagnosisDependencyDown:
		return BuiltinServiceDependency
	case DiagnosisResourceExhausted:
		return BuiltinServiceResource
	default:
		return ""
	}
}

// BuiltinDependenciesLeftOut is how many dependencies the procedure does not
// name, so the proposal can say so in a sentence.
func BuiltinDependenciesLeftOut(dependencies []DependencyState) int {
	checkable := 0
	for _, dependency := range dependencies {
		if dependency.Kind == "service" {
			checkable++
		}
	}
	if checkable <= MaxBuiltinDependencies {
		return 0
	}
	return checkable - MaxBuiltinDependencies
}

// BuiltinRunbook is the procedure for one id, filled in for one service.
func BuiltinRunbook(id string, input BuiltinInput) (Runbook, error) {
	if !slices.Contains(BuiltinRunbooks(), id) {
		return Runbook{}, fmt.Errorf("%s is not a procedure this product ships with", id)
	}
	if input.Service == "" {
		return Runbook{}, fmt.Errorf("%s has to say which service it is about", id)
	}
	unit := ServiceUnitName(input.Service)
	switch id {
	case BuiltinServiceRestart:
		return builtinRestart(id, unit, input, false), nil
	case BuiltinServiceRestartDatabase:
		return builtinRestart(id, unit, input, true), nil
	case BuiltinServiceCrashLoop:
		return builtinCrashLoop(unit, input), nil
	case BuiltinServiceDependency:
		return builtinDependency(unit, input), nil
	default:
		return builtinResource(unit, input), nil
	}
}

// builtinRestart recovers a service that is stopped or failed: collect the
// evidence, check what it needs, restart it, and prove it stayed up.
//
// One approval, at the top, covering all of it. A stopped service is therefore
// recovered with one approval from log collection through restart to a proven
// check, and the dry run shows every step so the approver reads the whole thing
// before approving any of it.
func builtinRestart(id, unit string, input BuiltinInput, database bool) Runbook {
	name := "Recover a stopped or failed service"
	if database {
		name = "Recover a stopped or failed database service"
	}
	steps := []RunbookStep{{
		Name:      "Approve this recovery",
		Kind:      RunStepApproval,
		OnFailure: OnFailureHandover,
	}, {
		Name:      "Check the node is reporting",
		Kind:      RunStepVerify,
		OnFailure: OnFailureStop,
		Condition: &RunCondition{Fact: FactAgentOnline},
	}, captureLogs("Collect the error log from before the fix", input.Now, recoveryLogMinutes, recoveryLogLines)}

	// What it needs, checked before anything is restarted: restarting a service
	// whose dependency is down makes nothing better.
	steps = append(steps, dependencyChecks(input.Dependencies)...)

	if database {
		// The second look, at the moment it matters. Restarting a standby, a
		// server in recovery, or one member of a protection group can make a
		// failure worse, and none of the three is anything this product can
		// read; the warning and its facts travel on the run rather than in
		// this step's name.
		steps = append(steps, RunbookStep{
			Name:      "Approve restarting the database",
			Kind:      RunStepApproval,
			OnFailure: OnFailureHandover,
		})
	}

	steps = append(steps, RunbookStep{
		Name:       "Restart the service",
		Operation:  "service.restart",
		Parameters: map[string]string{"service": unit},
		OnFailure:  OnFailureHandover,
	}, RunbookStep{
		Name:           "Wait for it to come up",
		Kind:           RunStepWait,
		OnFailure:      OnFailureHandover,
		TimeoutSeconds: 120,
		Condition:      &RunCondition{Fact: FactServiceState, Unit: unit, Expect: string(ServiceActive)},
	})

	// Only where somebody chose a check that names a port. Waiting for a port
	// nobody declared would wait until the step ran out, every time.
	if input.Port > 0 && (input.HealthCheck == HealthCheckListenPort || input.HealthCheck == HealthCheckHTTP) {
		steps = append(steps, RunbookStep{
			Name:      "Check it is answering on its port",
			Kind:      RunStepVerify,
			OnFailure: OnFailureHandover,
			Condition: &RunCondition{Fact: FactPortListening, Port: input.Port},
		})
	}

	// And the step that makes this a recovery rather than a restart: the
	// service has to still be up a minute later. One that started and died
	// again has a newer activeEnterAt, so the condition goes false, this wait
	// runs out, and the run hands over with everything above it on the record.
	watch := input.watchSeconds()
	steps = append(steps, RunbookStep{
		Name:           "Prove it stayed up",
		Kind:           RunStepWait,
		OnFailure:      OnFailureHandover,
		TimeoutSeconds: watch + serviceWatchGraceSeconds,
		Condition:      &RunCondition{Fact: FactServiceActiveFor, Unit: unit, ForSeconds: watch},
	})
	return builtinOf(id, name,
		"Collects the error log, checks what the service needs, restarts it, and proves it stayed up. One approval covers all of it.",
		steps)
}

// builtinCrashLoop collects the evidence and hands over. It never restarts
// anything: systemd is already restarting the service, and a product that
// joined in would be adding one more hand to a loop that needs none. Its last
// step is expected to fail, and failing is how the evidence reaches a person --
// that is the procedure's purpose and not a malfunction.
func builtinCrashLoop(unit string, input BuiltinInput) Runbook {
	return builtinOf(BuiltinServiceCrashLoop, "Collect the evidence for a service that keeps restarting",
		"Collects a longer error log and hands over to a person. It restarts nothing: systemd is already restarting it.",
		[]RunbookStep{{
			Name:      "Approve collecting the evidence",
			Kind:      RunStepApproval,
			OnFailure: OnFailureHandover,
		}, captureLogs("Collect the error log for the whole loop", input.Now, crashLoopLogMinutes, crashLoopLogLines), {
			Name: "Check whether it is up now",
			Kind: RunStepVerify,
			// Expected to fail, which is what hands the run to a person with
			// the log attached. Nothing below it would run anyway.
			OnFailure: OnFailureHandover,
			Condition: &RunCondition{Fact: FactServiceState, Unit: unit, Expect: string(ServiceActive)},
		}})
}

// builtinDependency names what to recover first and in what order. It does not
// restart the service that is waiting: the first dependency that is down fails
// its check and the run hands over naming it, which is the order to recover in.
func builtinDependency(unit string, input BuiltinInput) Runbook {
	steps := []RunbookStep{{
		Name:      "Approve collecting the evidence",
		Kind:      RunStepApproval,
		OnFailure: OnFailureHandover,
	}, captureLogs("Collect the error log", input.Now, recoveryLogMinutes, recoveryLogLines)}
	steps = append(steps, dependencyChecks(input.Dependencies)...)
	return builtinOf(BuiltinServiceDependency, "Find what "+unit+" is waiting for",
		"Checks each thing the service needs, in the order they have to come back in. The first one that is down "+
			"is where the recovery starts. It restarts nothing.",
		steps)
}

// builtinResource collects the evidence and stops. There is no clean-up action
// in this product, so the procedure does not pretend to have one: its last step
// is whether the reading has come back below its limit, and a person deals with
// the node.
func builtinResource(unit string, input BuiltinInput) Runbook {
	_ = unit
	return builtinOf(BuiltinServiceResource, "Collect the evidence for a node that is out of disk or memory",
		"Collects the error log and checks whether the node has come back under its limit. It frees nothing and "+
			"restarts nothing: a node that cannot write needs a person.",
		[]RunbookStep{{
			Name:      "Approve collecting the evidence",
			Kind:      RunStepApproval,
			OnFailure: OnFailureHandover,
		}, captureLogs("Collect the error log", input.Now, recoveryLogMinutes, recoveryLogLines), {
			Name:      "Check the node is back under its limit",
			Kind:      RunStepVerify,
			OnFailure: OnFailureHandover,
			Condition: &RunCondition{
				Fact: FactMetricThreshold, Metric: DiagnosisDiskMetric,
				Compare: CompareBelow, Threshold: ResourceExhaustedPercent,
			},
		}})
}

// dependencyChecks is one check per required service, in order, capped. A
// mount is left out: the engine reads no mount fact, so a step naming one would
// be a check that could never be read, and the proposal names it instead.
func dependencyChecks(dependencies []DependencyState) []RunbookStep {
	steps := []RunbookStep{}
	for _, dependency := range dependencies {
		if dependency.Kind != "service" || len(steps) == MaxBuiltinDependencies {
			continue
		}
		// A dependency whose state nobody read gets no check, because a check
		// on it cannot pass. Every real service requires at least one target,
		// and a target is not a service: the agent lists units with
		// --type=service, so a target is never reported and reads as unknown.
		// The engine resolves a condition's unit through ServiceUnitName,
		// which appends .service to a name without it, so a check on
		// sysinit.target asks after sysinit.target.service -- a unit no host
		// has. On a live run that stopped the recovery at the dependency gate,
		// before the restart, on a service whose dependencies were all fine.
		//
		// An unread dependency is still named in the diagnosis the operator
		// approves from. That is where "nobody could read this one" belongs; a
		// step that cannot pass is not a way of saying it.
		if dependency.State == DependencyStateUnknown {
			continue
		}
		steps = append(steps, RunbookStep{
			Name:      "Check " + dependency.Name + " is up",
			Kind:      RunStepVerify,
			OnFailure: OnFailureHandover,
			Condition: &RunCondition{Fact: FactServiceState, Unit: dependency.Name, Expect: string(ServiceActive)},
		})
	}
	return steps
}

// captureLogs is the evidence step. The agent reads only the fixed sources in
// its own allow list, and there is no per-unit source among them, so the
// closest honest capture is the node's error log for the window: it is the
// node's errors for the window, not the unit's own journal, and the step's own
// name says which so nobody reads the capture as more than it is.
//
// The window is an absolute instant rather than a relative one, because the
// server's own validator holds a captured window to an RFC3339 time and so a
// relative one could not be copied into an editable procedure. It is counted
// from the server's clock and read by the node's, which for a window this wide
// is a difference of seconds against thirty minutes.
func captureLogs(name string, now time.Time, minutes, lines int) RunbookStep {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return RunbookStep{
		Name:      name,
		Operation: "logs.capture",
		Parameters: map[string]string{
			"source":   "syslog",
			"priority": "error",
			"since":    now.Add(-time.Duration(minutes) * time.Minute).UTC().Format(time.RFC3339),
			"lines":    strconv.Itoa(lines),
		},
		OnFailure: OnFailureHandover,
	}
}

// builtinOf is the runbook every built-in is. Risk is high wherever the
// procedure restarts something, because that is what the runbook validator
// holds a restart to, and the two must not be able to disagree.
func builtinOf(id, name, description string, steps []RunbookStep) Runbook {
	risk := "low"
	for _, step := range steps {
		if step.Operation == "service.restart" {
			risk = "high"
		}
	}
	return Runbook{
		ID: id, Name: name, Description: description, Risk: risk,
		Version: BuiltinRunbookVersion, Steps: steps,
	}
}
