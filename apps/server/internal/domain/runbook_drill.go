package domain

import (
	"fmt"
	"slices"
	"strings"
)

// A restore drill is the one action in this product that writes a copy of real
// customer data onto a host, and the one that starts a second database beside
// a live one. Everything else a procedure may do changes a service's state and
// can be undone by putting it back; this writes data, and whether it was
// wanted is a question only a person can answer.
//
// So a procedure that starts a drill is held to carrying an approval step that
// a drill cannot be reached without. High risk does not do it: the engine
// never reads risk, and a high-risk procedure whose only step is a drill runs
// with no approval at all. An approval step is the only thing in the engine
// that stops and waits for a person.
//
// A status or a release is not held to one. A status reads a record and
// touches nothing; a release removes what a drill restored, and a procedure
// that cannot clean up without a second approval is a procedure that leaves
// customer data on a host.

// DrillStepsWithoutApproval is every drill step a run could reach without an
// approval step having run first, named as the procedure names them. An empty
// answer means every path to every drill passes an approval.
//
// Control flow is followed rather than assumed: a step falls through to the
// next one and a branch step may jump to any step it names, so a procedure
// that branches over its approval straight to the drill is caught. The walk
// over-approximates -- it does not read conditions, so it treats every branch
// as able to go every way it names -- which is the safe direction: a path it
// imagines costs an approval step, and a path it missed would cost a restore
// nobody asked for.
func DrillStepsWithoutApproval(steps []RunbookStep) []string {
	index := map[string]int{}
	for i, step := range steps {
		index[step.Name] = i
	}
	// seen[i] is true once step i has been reached on some path along which no
	// approval has run.
	seen := make([]bool, len(steps))
	var unapproved []string
	var walk func(at int)
	walk = func(at int) {
		if at < 0 || at >= len(steps) || seen[at] {
			return
		}
		seen[at] = true
		step := steps[at]
		if RunStepKind(step) == RunStepApproval {
			// Every path through this step has stopped for a person, so
			// nothing beyond it is reached without one by way of this step.
			return
		}
		if RunStepKind(step) == RunStepAction && step.Operation == DrillStartAction {
			unapproved = append(unapproved, step.Name)
		}
		for _, target := range branchTargets(step) {
			if to, ok := index[target]; ok {
				walk(to)
			}
		}
		walk(at + 1)
	}
	if len(steps) > 0 {
		walk(0)
	}
	return unapproved
}

// branchTargets is every step a branch step may jump to.
func branchTargets(step RunbookStep) []string {
	if step.Branch == nil {
		return nil
	}
	targets := make([]string, 0, 3)
	for _, target := range []string{step.Branch.OnTrue, step.Branch.OnFalse, step.Branch.OnUnknown} {
		if name := strings.TrimSpace(target); name != "" {
			targets = append(targets, name)
		}
	}
	return targets
}

// DrillApprovalRefusal is why a procedure that starts a drill cannot be stored
// or run, in words an operator can act on, and empty when there is nothing
// wrong with it.
func DrillApprovalRefusal(steps []RunbookStep) string {
	unapproved := DrillStepsWithoutApproval(steps)
	if len(unapproved) == 0 {
		return ""
	}
	slices.Sort(unapproved)
	return fmt.Sprintf("a restore drill writes a copy of real customer data onto the host, so %s has to be reached through an approval step and a person has to approve it. "+
		"Add an approval step before it, and check that no branch goes round the approval. "+
		"High risk is not enough on its own: risk is what an approver reads, and only an approval step stops and waits for one",
		strings.Join(quoted(unapproved), " and "))
}

func quoted(names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, `"`+name+`"`)
	}
	return out
}

// ProcedureStartsADrill reports whether a procedure begins a restore drill at
// all, which is what the console reads to show that this is a drill and not a
// recovery.
func ProcedureStartsADrill(steps []RunbookStep) bool {
	for _, step := range steps {
		if RunStepKind(step) == RunStepAction && step.Operation == DrillStartAction {
			return true
		}
	}
	return false
}
