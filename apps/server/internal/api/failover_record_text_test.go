package api

import (
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The downloaded record is what somebody carries into a room with an examiner
// in it, and nothing below this line was covered: the text itself had no test,
// which is how a canned sentence asserting a finding nobody made survived in it.

func TestTheDownloadedRecordQuotesThePersonWhoAnsweredAStep(t *testing.T) {
	wrote := "this host's agent is gone, so nothing on it can hold the unit down and this step can never settle. " +
		"I am letting the procedure carry on to the power fence"
	record := domain.FailoverRecord{
		GroupName: "Ledger", RunID: "run-1", Status: domain.RunSucceeded,
		Steps: []domain.FailoverRecordStep{
			{Index: 0, Name: "Hold the unit down", Kind: domain.RunStepAction, Status: domain.RunStepUnknown,
				Decision:    "a person decided this execution should carry on past this step: sue",
				Observation: wrote, ObservedBy: "sue", Person: true},
			{Index: 1, Name: "Promote", Kind: domain.RunStepAction, Status: domain.RunStepSucceeded},
		},
	}
	text := failoverRecordText(record)
	for _, want := range []string{"sue wrote:", "can never settle", "carry on past this step"} {
		if !strings.Contains(text, want) {
			t.Errorf("the record does not carry %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "took effect") {
		t.Errorf("the record asserts the step took effect:\n%s", text)
	}
	// A step nobody answered quotes nobody.
	if strings.Count(text, " wrote:") != 1 {
		t.Errorf("the record quotes somebody about a step nobody answered:\n%s", text)
	}
	// Every line a person reads fits on a page. A record printed with one
	// 160-character line in it is a record somebody retypes by hand.
	for _, line := range strings.Split(text, "\n") {
		if len(line) > 100 {
			t.Errorf("a %d character line in the record: %q", len(line), line)
		}
	}
}

func TestWrappingAPersonsWordsNeverBreaksOneOfThem(t *testing.T) {
	long := "kv-drfd-db-a.service.with.a.very.long.unit.name.that.is.longer.than.the.width.allowed"
	lines := wrapWords("the unit "+long+" would not hold", 20)
	joined := strings.Join(lines, " ")
	if joined != "the unit "+long+" would not hold" {
		t.Fatalf("wrapping changed the words: %q", joined)
	}
	found := false
	for _, line := range lines {
		if line == long {
			found = true
		}
	}
	if !found {
		t.Errorf("a word longer than the width was broken in half: %q", lines)
	}
	if wrapWords("   ", 20) != nil {
		t.Error("blank words wrap to a line of nothing")
	}
}

// The record printed "a person decided: <whatever was in Decision>", and the
// engine writes its own outcome there for every step that finishes. Every
// ordinary step in every record therefore named a decision a person never made.
func TestTheRecordDoesNotPutAPersonBehindTheEnginesOwnOutcome(t *testing.T) {
	record := domain.FailoverRecord{
		GroupName: "Ledger", RunID: "run-1", Status: domain.RunSucceeded,
		Steps: []domain.FailoverRecordStep{
			{Index: 0, Name: "Hold the unit down", Kind: domain.RunStepAction,
				Status: domain.RunStepSucceeded, Decision: "the node reported it done"},
			{Index: 1, Name: "Promote", Kind: domain.RunStepAction,
				Status: domain.RunStepSucceeded, Decision: "notified"},
			{Index: 2, Name: "Carry on", Kind: domain.RunStepAction, Status: domain.RunStepUnknown,
				Decision:    "a person decided this execution should carry on past this step: sue",
				Observation: "the agent is gone", ObservedBy: "sue", Person: true},
		},
	}
	text := failoverRecordText(record)
	if strings.Contains(text, "a person decided: the node reported it done") ||
		strings.Contains(text, "a person decided: notified") {
		t.Errorf("the record puts a person behind an outcome the engine wrote:\n%s", text)
	}
	// What a person really decided still reads as theirs, and says it once.
	if !strings.Contains(text, "decision: a person decided this execution should carry on past this step: sue") {
		t.Errorf("the record lost the decision sue made:\n%s", text)
	}
	if strings.Contains(text, "a person decided: a person decided") {
		t.Errorf("the record says a person decided twice over:\n%s", text)
	}
	// Every outcome is still on the record: dropping the claim must not drop
	// the fact, because an examiner reads what each step came to.
	for _, want := range []string{"the node reported it done", "notified"} {
		if !strings.Contains(text, want) {
			t.Errorf("the record no longer says %q at all:\n%s", want, text)
		}
	}
}

// The timing block must not contradict the record's own closing section. A
// promote that was sent and never answered appears twice in this document: in
// the run body as unknown, and under WHAT THIS RECORD CANNOT SAY in the step's
// own words. The field a reader checks first used to override both with
// "(never)", which is a claim nobody in possession of this record can make --
// and the one circumstance where it matters most, because a promote that may
// have taken effect is the second-writer case.
func TestATimingTheRecordCannotPlaceDoesNotReadAsNeverHappened(t *testing.T) {
	record := domain.FailoverRecord{
		GroupName: "Ledger", RunID: "run-1", Status: domain.RunFailed,
		Timing: domain.FailoverTiming{CannotPlace: []string{domain.TimingPromoted}},
		Steps: []domain.FailoverRecordStep{
			{Index: 0, Name: "Promote kv-drfd-pg", Kind: domain.RunStepAction, Status: domain.RunStepUnknown,
				Error: "the record of this step is gone and whether it ran cannot be established"},
		},
	}
	text := failoverRecordText(record)

	promoted := ""
	for _, row := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(row), "Promoted:") {
			promoted = strings.TrimSpace(row)
		}
	}
	if promoted == "" {
		t.Fatalf("the record has no Promoted line:\n%s", text)
	}
	if strings.Contains(promoted, "(never)") {
		t.Errorf("the record says the promote never happened while its own closing section says whether it "+
			"ran cannot be established: %q", promoted)
	}
	for _, want := range []string{"not known", "read the host"} {
		if !strings.Contains(promoted, want) {
			t.Errorf("the Promoted line does not say %q: %q", want, promoted)
		}
	}
	// A moment nothing was ever dispatched for still reads as never: the two
	// must not be collapsed in the other direction either.
	if !strings.Contains(text, "Proven:       (never)") {
		t.Errorf("a step that never ran no longer reads as never:\n%s", text)
	}
}

// The download keeps the three ways a server was stopped apart, and says a
// moment nobody asked about was not asked about.
func TestTheDownloadedRecordClaimsNoMoreThanWasRead(t *testing.T) {
	text := failoverRecordText(domain.FailoverRecord{
		Proven: 2, Attested: 1, Timing: domain.FailoverTiming{ProofNotAsked: true},
		Fences: []domain.FenceAccount{
			{Name: "r1n10", How: domain.SettledProven}, {Name: "r1n11", How: domain.SettledHeld},
			{Name: "r1n12", How: domain.SettledAttested},
		},
	})
	for _, want := range []string{
		"REPORTED OFF BY ITS CONTROLLER", "proven on the host: 1.", "nothing reading the server: 1.",
		"not a measurement): 1.", "Proven:       (not asked",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the download does not say %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "FENCED") {
		t.Errorf("a controller's report reads as a fact about the server:\n%s", text)
	}
}
