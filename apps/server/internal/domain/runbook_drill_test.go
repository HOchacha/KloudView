package domain

import (
	"strings"
	"testing"
)

// drillStep is the step that starts a restore drill.
func drillStep(name string) RunbookStep {
	return RunbookStep{Name: name, Operation: DrillStartAction,
		Parameters: map[string]string{"drill": "ledger-restore", "systemIdentifier": "7312345678901234567"}}
}

func approvalStep(name string) RunbookStep {
	return RunbookStep{Name: name, Kind: RunStepApproval}
}

func TestADrillCannotBeReachedWithoutAnApproval(t *testing.T) {
	for _, testCase := range []struct {
		name       string
		steps      []RunbookStep
		unapproved []string
	}{
		{
			name:       "a drill on its own",
			steps:      []RunbookStep{drillStep("restore the copy")},
			unapproved: []string{"restore the copy"},
		},
		{
			name:       "an approval before it",
			steps:      []RunbookStep{approvalStep("let a person decide"), drillStep("restore the copy")},
			unapproved: nil,
		},
		{
			name:       "an approval after it",
			steps:      []RunbookStep{drillStep("restore the copy"), approvalStep("let a person decide")},
			unapproved: []string{"restore the copy"},
		},
		{
			// The reason this is a walk and not a comparison of two step
			// numbers. The approval is before the drill in the list and the
			// branch goes straight past it.
			name: "a branch that goes round the approval",
			steps: []RunbookStep{
				{Name: "is the copy fresh", Kind: RunStepBranch,
					Branch: &RunbookBranch{OnTrue: "restore the copy", OnFalse: "let a person decide"}},
				approvalStep("let a person decide"),
				drillStep("restore the copy"),
			},
			unapproved: []string{"restore the copy"},
		},
		{
			name: "a branch whose every way passes an approval",
			steps: []RunbookStep{
				{Name: "is the copy fresh", Kind: RunStepBranch,
					Branch: &RunbookBranch{OnTrue: "let a person decide", OnFalse: "let a person decide"}},
				approvalStep("let a person decide"),
				drillStep("restore the copy"),
			},
			unapproved: nil,
		},
		{
			// A branch that names no step for one of its answers falls
			// through, and falling through from the first step reaches the
			// approval, so this one is approved.
			name: "a branch that falls through to the approval",
			steps: []RunbookStep{
				{Name: "is the copy fresh", Kind: RunStepBranch,
					Branch: &RunbookBranch{OnTrue: "let a person decide"}},
				approvalStep("let a person decide"),
				drillStep("restore the copy"),
			},
			unapproved: nil,
		},
		{
			name: "two drills and one approval between them",
			steps: []RunbookStep{
				drillStep("restore the first copy"),
				approvalStep("let a person decide"),
				drillStep("restore the second copy"),
			},
			unapproved: []string{"restore the first copy"},
		},
		{
			// Status and release are not held to an approval. A procedure
			// that cannot clean up without a second approval is one that
			// leaves customer data on a host.
			name: "a status and a release with no approval",
			steps: []RunbookStep{
				{Name: "read the record", Operation: "drill.status", Parameters: map[string]string{"drill": "ledger-restore"}},
				{Name: "remove what it restored", Operation: "drill.release", Parameters: map[string]string{"drill": "ledger-restore"}},
			},
			unapproved: nil,
		},
		{
			name:       "a procedure with no drill at all",
			steps:      []RunbookStep{{Name: "stop the service", Operation: "service.fence", Parameters: map[string]string{"service": "postgresql.service"}}},
			unapproved: nil,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			got := DrillStepsWithoutApproval(testCase.steps)
			if len(got) != len(testCase.unapproved) {
				t.Fatalf("reached %v without an approval, expected %v", got, testCase.unapproved)
			}
			for i, name := range testCase.unapproved {
				if got[i] != name {
					t.Errorf("step %d is %q, expected %q", i, got[i], name)
				}
			}
			refusal := DrillApprovalRefusal(testCase.steps)
			if len(testCase.unapproved) == 0 {
				if refusal != "" {
					t.Errorf("this procedure is refused and should not be: %s", refusal)
				}
				return
			}
			if refusal == "" {
				t.Fatal("a drill that no approval comes before is not refused")
			}
			// The refusal has to name the step and say what to do, because an
			// operator reads it while they are writing the procedure.
			for _, want := range []string{testCase.unapproved[0], "approval step", "customer data"} {
				if !strings.Contains(refusal, want) {
					t.Errorf("the refusal does not mention %q: %s", want, refusal)
				}
			}
		})
	}
}

// A cycle in the branches must not hang the walk, and must not hide a drill
// behind it either.
func TestADrillBehindABranchCycleIsStillFound(t *testing.T) {
	steps := []RunbookStep{
		{Name: "first", Kind: RunStepBranch, Branch: &RunbookBranch{OnTrue: "second"}},
		{Name: "second", Kind: RunStepBranch, Branch: &RunbookBranch{OnTrue: "first", OnFalse: "restore the copy"}},
		drillStep("restore the copy"),
	}
	if got := DrillStepsWithoutApproval(steps); len(got) != 1 || got[0] != "restore the copy" {
		t.Fatalf("reached %v without an approval, expected the drill step", got)
	}
}

func TestAProcedureSaysWhetherItStartsADrill(t *testing.T) {
	if ProcedureStartsADrill([]RunbookStep{{Name: "stop", Operation: "service.fence"}}) {
		t.Error("a procedure with no drill says it starts one")
	}
	if !ProcedureStartsADrill([]RunbookStep{approvalStep("ask"), drillStep("restore")}) {
		t.Error("a procedure that starts a drill says it does not")
	}
}

// Releasing a drill undoes starting one, so a procedure can say what to do
// when a drill fails part way through.
func TestStartingADrillIsUndoneByReleasingIt(t *testing.T) {
	undo, ok := ActuatorUndo(DrillStartAction)
	if !ok || undo != "drill.release" {
		t.Fatalf("drill.start is undone by %q (%v), expected drill.release", undo, ok)
	}
	if _, ok := ActuatorUndo("drill.release"); ok {
		t.Error("releasing a drill is undone by something, and there is nothing to put back")
	}
}
