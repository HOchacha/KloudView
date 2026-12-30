package domain

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// Never two writers.
//
// This file holds the one rule the rest of this product exists to keep: nothing
// on the recovery side may be promoted, given a service address or given
// traffic until every server that could still write has been stopped from
// writing -- by a proof, or by two people saying so.
//
// It is checked in three places, and all three read from here:
//
//   - when a procedure is saved, so a procedure that could get round the rule
//     cannot be stored;
//   - when a run is asked for, so a procedure stored before this rule existed,
//     or imported, is refused at the door rather than part way through;
//   - inside the engine, before the step that would write is dispatched, where
//     what is read is the run's own record and not the procedure.
//
// The first two read the procedure; the third reads what actually happened. A
// procedure that passes the first two and a fence that came back unproven is
// still refused by the third, which is the case the first two cannot see.
//
// The procedure is read as a graph, not as a list. A branch is how an edited or
// copied procedure gets round a rule read down the page: one arm fences and the
// other jumps straight to the promote, and read in order the fence comes first.

// SafetyViolation is one step that may not be where it is, and why.
type SafetyViolation struct {
	Index  int    `json:"index"`
	Name   string `json:"name"`
	Step   string `json:"step"`
	Reason string `json:"reason"`
}

// fenceProvingOperations are the agent actions whose success means a server has
// been stopped from writing. The server's own fencing steps are named
// separately below, because they live in a different field.
var fenceProvingOperations = map[string]bool{
	// A held service cannot be started by systemd, by a timer, by a dependency
	// or by a reboot, and the actuator proves its declared ports are closed
	// before it says so. That is the strongest statement available about a host
	// that still answers.
	"service.fence": true,
}

// writeEnablingOperations are the agent actions that let the recovery side
// accept writes or answer for a service address.
//
// service.start and service.restart are deliberately not here. They are how
// every ordinary service recovery works, on a host nobody is failing over, and
// a rule that called them write-enabling would refuse every built-in procedure
// this product ships. What makes a failover a failover is the promote and the
// address, and those are what this guards.
var writeEnablingOperations = map[string]bool{
	"postgres.promote": true,
	"vip.add":          true,
}

// approvalRequiredOperations are the agent actions nobody may ask a host to
// carry out without a person having approved the procedure first: the ones that
// fence, promote or move an address. 전자금융감독규정 제23조 asks for the
// decision to be a person's and for the record to name them.
var approvalRequiredOperations = map[string]bool{
	"service.fence":    true,
	"postgres.promote": true,
	"vip.add":          true,
	"vip.remove":       true,
}

// FenceProvingStep reports whether this step, on success, settles that a server
// which could write has been stopped from writing.
func FenceProvingStep(step RunbookStep) bool {
	switch RunStepKind(step) {
	case RunStepServer:
		return step.Operation == ServerStepPowerFence || step.Operation == ServerStepFenceAttested
	case RunStepAction:
		return fenceProvingOperations[step.Operation]
	}
	return false
}

// WriteEnablingStep reports whether this step lets the side it acts on accept
// writes or take traffic.
func WriteEnablingStep(step RunbookStep) bool {
	switch RunStepKind(step) {
	case RunStepServer:
		return step.Operation == ServerStepTrafficSwitch
	case RunStepAction:
		return writeEnablingOperations[step.Operation]
	}
	return false
}

// ApprovalRequiredStep reports whether a person has to have approved the
// procedure before this step runs.
func ApprovalRequiredStep(step RunbookStep) bool {
	switch RunStepKind(step) {
	case RunStepServer:
		// Waiting for two people is not itself a change: it changes nothing on
		// any host and its whole content is people saying what they looked at.
		// The approval this rule is about is the one before the power goes.
		return step.Operation == ServerStepPowerFence || step.Operation == ServerStepTrafficSwitch
	case RunStepAction:
		return approvalRequiredOperations[step.Operation]
	}
	return false
}

// FenceProvingSteps, WriteEnablingSteps and ApprovalRequiredSteps name what
// each rule is about, for the API reference and the console. They are derived
// from the maps above so a step added to one is never left out of what the
// documentation says.
func FenceProvingSteps() []string {
	names := []string{ServerStepPowerFence, ServerStepFenceAttested}
	for name := range fenceProvingOperations {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func WriteEnablingSteps() []string {
	names := []string{ServerStepTrafficSwitch}
	for name := range writeEnablingOperations {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func ApprovalRequiredSteps() []string {
	names := []string{ServerStepPowerFence, ServerStepTrafficSwitch}
	for name := range approvalRequiredOperations {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// StepSuccessors are the steps a run may arrive at from this one, having got
// through it. A failing step never carries on: every failure policy either
// stops the run or hands it to a person, so the only way forward is through.
//
// It is NextStep that answers, once per branch outcome, so the graph this
// analysis walks and the graph the engine walks cannot drift: a change to how a
// branch is taken changes both at once.
func StepSuccessors(steps []RunbookStep, from int) []int {
	if from < 0 || from >= len(steps) {
		return nil
	}
	seen := map[int]bool{}
	for _, outcome := range []string{ConditionTrue, ConditionFalse, ConditionUnknown} {
		if next, done := NextStep(steps, from, outcome); !done {
			seen[next] = true
		}
	}
	targets := make([]int, 0, len(seen))
	for index := range seen {
		targets = append(targets, index)
	}
	sort.Ints(targets)
	return targets
}

// GuardedSteps answers, for every step, whether every path that reaches it
// passes a step the guard accepts first.
//
// A branch may only ever point forward -- NextStep enforces that -- so the
// procedure is a graph whose every edge runs from a lower index to a higher
// one. One pass in index order is therefore exact: when a step is read, every
// path into it has already been accounted for.
//
// A step no path reaches is reported guarded. Nothing arrives at it, so
// refusing the procedure on its account would be refusing it for a step that
// cannot run.
func GuardedSteps(steps []RunbookStep, guard func(RunbookStep) bool) []bool {
	guarded := make([]bool, len(steps))
	if len(steps) == 0 {
		return guarded
	}
	reached := make([]bool, len(steps))
	reached[0] = true
	for index := range steps {
		if !reached[index] {
			continue
		}
		// What is true of every path out of this step: either something before
		// it guarded it, or it is the guard.
		passes := guarded[index] || guard(steps[index])
		for _, next := range StepSuccessors(steps, index) {
			if !reached[next] {
				reached[next] = true
				guarded[next] = passes
				continue
			}
			guarded[next] = guarded[next] && passes
		}
	}
	for index := range guarded {
		if !reached[index] {
			guarded[index] = true
		}
	}
	return guarded
}

// stepAndUndo is a step's two typed actions: the one it runs and the one its
// failure policy would run instead. Both reach a host, so both are read by
// every rule here. A rule that read only the first would be got round by
// declaring the dangerous half as an undo.
func stepAndUndo(step RunbookStep) []RunbookStep {
	steps := []RunbookStep{step}
	if step.UndoOperation != "" {
		steps = append(steps, RunbookStep{
			Name: step.Name, Operation: step.UndoOperation, Parameters: step.UndoParameters, TargetID: step.TargetID,
		})
	}
	return steps
}

// anyOf reports whether the step or its undo satisfies the test.
func anyOf(step RunbookStep, test func(RunbookStep) bool) bool {
	for _, half := range stepAndUndo(step) {
		if test(half) {
			return true
		}
	}
	return false
}

// UnfencedWrites is every step in a procedure that would let a side write
// without a fence being certain before it.
func UnfencedWrites(steps []RunbookStep) []SafetyViolation {
	violations := []SafetyViolation{}
	fenced := GuardedSteps(steps, FenceProvingStep)
	for index, step := range steps {
		if !anyOf(step, WriteEnablingStep) || fenced[index] {
			continue
		}
		violations = append(violations, SafetyViolation{
			Index: index, Name: step.Name, Step: stepWords(step),
			Reason: fmt.Sprintf("%s lets the recovery side write, and this procedure can reach it without having fenced "+
				"the server that could still be writing. Put one of %v on every way into it. Two servers writing to one "+
				"set of data is the failure this product exists to prevent, and no grant or setting gets round it",
				stepWords(step), FenceProvingSteps()),
		})
	}
	return violations
}

// UnapprovedChanges is every step that fences, cuts power, promotes, moves an
// address or moves traffic with no approval certain before it.
func UnapprovedChanges(steps []RunbookStep) []SafetyViolation {
	violations := []SafetyViolation{}
	approved := GuardedSteps(steps, func(step RunbookStep) bool { return RunStepKind(step) == RunStepApproval })
	for index, step := range steps {
		if !anyOf(step, ApprovalRequiredStep) || approved[index] {
			continue
		}
		violations = append(violations, SafetyViolation{
			Index: index, Name: step.Name, Step: stepWords(step),
			Reason: fmt.Sprintf("%s changes something a person has to have agreed to, and this procedure can reach it "+
				"without an approval step. Put one on every way into it", stepWords(step)),
		})
	}
	return violations
}

// ---- the third place: what this run actually did ----

// How a server was stopped from writing. The three are not the same statement
// and no record reads one for another. The words are the ones the rest of the
// product already uses: FenceProven is a power state read twice, and the other
// two are named here because nothing had to name them before.
const (
	// SettledProven is the server's own controller having read the power off
	// twice, ten seconds apart, with the server silent.
	SettledProven = FenceProven
	// SettledAttested is two people having said so, under their own accounts,
	// within the last half hour. Nothing measured it.
	SettledAttested = "attested"
	// SettledHeld is the service held down by the host's own actuator, with
	// its declared ports proven closed. It says the service on that host
	// cannot be started; it says nothing about the host's data being reachable
	// from anywhere else, which is the gap docs/actuator.md sets out.
	SettledHeld = "held"
)

// FenceSettlement is one node this run stopped from writing, and how.
type FenceSettlement struct {
	NodeID string `json:"nodeId"`
	How    string `json:"how"`
	Step   string `json:"step"`
	// At is when the step finished, which is the last moment it speaks for.
	At time.Time `json:"at,omitzero"`
}

// StepTargets are the nodes one step acts on: the one it names, where it names
// one, and every target of the run otherwise.
//
// A step naming a node the run does not carry acts on nothing. A run is refused
// before it starts for exactly that, so reaching it here means a record written
// by another build -- and acting on every node instead would be the one answer
// that could cut the power to a server nobody meant to touch.
func StepTargets(step RunbookStep, runTargets []string) []string {
	node := strings.TrimSpace(step.TargetID)
	if node == "" {
		return runTargets
	}
	if slices.Contains(runTargets, node) {
		return []string{node}
	}
	return nil
}

// fenceSettlementKind is what a fence step that finished proved.
func fenceSettlementKind(step RunbookStep) string {
	switch {
	case RunStepKind(step) == RunStepServer && step.Operation == ServerStepPowerFence:
		return SettledProven
	case RunStepKind(step) == RunStepServer && step.Operation == ServerStepFenceAttested:
		return SettledAttested
	default:
		return SettledHeld
	}
}

// SettledFences is every node this run has stopped from writing, read from the
// run's own record.
//
// Only a step that finished counts. A fence that came back unknown is not one,
// however it was left: a person choosing to carry on past an unproven fence is
// a person taking responsibility, which the record says in those words, and it
// is not a proof. That distinction is the whole reason this is read from the
// record and not from the procedure.
func SettledFences(run RunbookRun) []FenceSettlement {
	settled := []FenceSettlement{}
	for _, step := range run.Steps {
		if step.Index < 0 || step.Index >= len(run.Procedure) {
			continue
		}
		declared := run.Procedure[step.Index]
		if !FenceProvingStep(declared) || step.Status != RunStepSucceeded {
			continue
		}
		how := fenceSettlementKind(declared)
		at := time.Time{}
		if step.FinishedAt != nil {
			at = *step.FinishedAt
		}
		for _, node := range StepTargets(declared, run.TargetIDs) {
			settled = append(settled, FenceSettlement{NodeID: node, How: how, Step: step.Name, At: at})
		}
	}
	return settled
}

// WriteRefusedByRecord is why this run may not carry out the step at stepIndex
// now, empty where it may. It is the last of the three checks and the only one
// that reads what happened rather than what was written.
//
// A procedure that passed the other two still arrives here with an unproven
// fence behind it, and this is where that run stops.
func WriteRefusedByRecord(run RunbookRun, stepIndex int) string {
	if stepIndex < 0 || stepIndex >= len(run.Procedure) {
		return ""
	}
	declared := run.Procedure[stepIndex]
	if !anyOf(declared, WriteEnablingStep) {
		return ""
	}
	settled := SettledFences(run)
	held := map[string]bool{}
	for _, fence := range settled {
		held[fence.NodeID] = true
	}
	// Two sources, and the run must satisfy both.
	//
	// FenceRequired is what the group said: every server that could still be
	// writing this group's data. It is the authority, and it is also the thing
	// most likely to be missing -- it travels through a store, and a store that
	// dropped it would leave this check with nothing to hold the run to.
	//
	// So the procedure's own fence steps are read as well. Every node a fence
	// step before this one aimed at must have settled, whatever the group said
	// or failed to say. That is not a weaker rule standing in for the first: it
	// is a second rule, and a run passes only by satisfying both. A fence step
	// that ran and did not settle refuses the write even on a run that names no
	// group at all.
	needed := map[string]bool{}
	for _, node := range run.FenceRequired {
		needed[node] = true
	}
	for index := 0; index < stepIndex && index < len(run.Procedure); index++ {
		step := run.Procedure[index]
		if !FenceProvingStep(step) {
			continue
		}
		for _, node := range StepTargets(step, run.TargetIDs) {
			needed[node] = true
		}
	}
	if len(needed) == 0 {
		// Nothing names a server to fence and no fence step ran before this
		// one. The procedure was held, when it was saved and again when the run
		// was asked for, to carrying a fence on every path into this step, so
		// arriving here with nothing settled means a fence was skipped rather
		// than that none was needed.
		if len(settled) > 0 {
			return ""
		}
		return fmt.Sprintf("%s would let a side write, and no fence in this run has settled. %s",
			stepWords(declared), fenceWayOut())
	}
	missing := []string{}
	for node := range needed {
		if !held[node] {
			missing = append(missing, node)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	slices.Sort(missing)
	return fmt.Sprintf("%s would let the recovery side write while %s could still be writing the same data. %s",
		stepWords(declared), englishList(missing), fenceWayOut())
}

// StepChangesAHost reports whether running this step changes the state of a
// machine, as against reading one or asking a person.
//
// It is what decides when a declaration stops being withdrawable. Withdrawing
// is meant to be one request while nothing has happened, and meaningless once
// something has: a declaration withdrawn after a server's power was cut would
// read as though the night had been called off, when a server is off.
//
// Reading is not changing. Rechecking the evidence, reading how far behind the
// copy is, asking the service whether it answers, and two people recording what
// they saw all leave every machine exactly as it was.
func StepChangesAHost(step RunbookStep) bool {
	switch step.Kind {
	case RunStepAction:
		// Everything the actuator carries out changes the host it runs on.
		return step.Operation != ""
	case RunStepServer:
		switch step.Operation {
		case ServerStepPowerFence, ServerStepTrafficSwitch:
			return true
		default:
			return false
		}
	default:
		return false
	}
}

// fenceWayOut is the sentence an operator needs after a refusal: what the
// product will accept, in the words the rest of it uses.
func fenceWayOut() string {
	return "Nothing goes further until the power is cut and proven, the service is held down and proven, " +
		"or two people each record what they saw at the rack. A person choosing to carry on past an unproven " +
		"fence is not one of the three: it is somebody taking responsibility, and it does not make a second " +
		"writer safe."
}

// englishList writes a few names the way a sentence does.
func englishList(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	default:
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
}

// stepWords is how a violation names a step's work: the operation where it has
// one, which is every step either rule is about.
func stepWords(step RunbookStep) string {
	if step.Operation != "" {
		return step.Operation
	}
	return RunStepKind(step)
}
