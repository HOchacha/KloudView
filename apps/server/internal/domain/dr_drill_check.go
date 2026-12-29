package domain

import (
	"fmt"
	"strings"
	"time"
)

// DrillIsNotAFailoverDrill is the one sentence everything that shows a drill
// has to carry. It is here, in the domain, so the API, the console and the
// documentation say the same words rather than three paraphrases that drift.
//
// The wording is checked against the regulations themselves. 전자금융감독규정
// 제23조제10항 asks for a drill that "재해복구센터로 실제 전환" -- actually
// switches over to the recovery centre; 제24조제1항 asks for a 비상대응훈련 run
// against a 행동매뉴얼; 행정안전부고시 제20조 defines its three forms as
// switching the live service over, simulating it, or walking a scenario
// through with the people who would carry it out. A restore drill does none of
// those.
const DrillIsNotAFailoverDrill = "A restore drill reads one backup back and measures it. " +
	"It is not a recovery switchover drill: it does not fail anything over, move any address, " +
	"or rehearse anybody, so it does not satisfy 전자금융감독규정 제23조제10항, 제24조제1항 " +
	"or 행정안전부고시 제20조."

// DrillIsNotAFailoverDrillKorean is the same sentence in Korean. The citations
// are not translated: a citation is read as it is written.
const DrillIsNotAFailoverDrillKorean = "복구 시험은 백업본 하나를 실제로 되살려 보고 시간을 재는 것입니다. " +
	"재해복구전환훈련이 아닙니다. 전환도, 주소 이동도, 인력 훈련도 하지 않으므로 " +
	"전자금융감독규정 제23조제10항·제24조제1항이나 행정안전부고시 제20조를 충족하지 않습니다."

// maxDrillChecks is the most questions one drill may report. The actuator
// allows sixteen declared checks and adds its own, so this is that with room
// and not a number a host can grow past by itself.
const maxDrillChecks = 32

// maxDrillStages is the most timed stages one drill may report: prepare,
// restore, recover, checks, cleanup, total, and room for one more.
const maxDrillStages = 8

// drillTextLimit bounds every free-text field a host sends. These are read by
// a person on a screen, and a host that sent a megabyte of them would be
// filling a console rather than reporting a drill.
const drillTextLimit = 2000

// CheckDrillRecord is what a host may report about a drill. Nothing here reads
// the host's word for what the drill proved: that is Passed(), which is
// computed from the checks every time it is asked.
func CheckDrillRecord(record DrillRecord) error {
	switch {
	case strings.TrimSpace(record.Drill) == "":
		return fmt.Errorf("a drill record has to name the declared drill it ran")
	case strings.TrimSpace(record.Tool) == "":
		return fmt.Errorf("a drill record has to name the tool it restored with")
	case record.StartedAt.IsZero():
		return fmt.Errorf("a drill record has to say when it started")
	}
	switch record.Status {
	case DrillRunning, DrillPassed, DrillFailed, DrillRefused:
	default:
		return fmt.Errorf("%q is not a drill status this server reads", clipDrillText(record.Status))
	}
	switch record.Cleanup {
	case DrillCleanupPending, DrillCleanupRemoved, DrillCleanupFailed:
	default:
		return fmt.Errorf("%q is not a clean-up outcome this server reads", clipDrillText(record.Cleanup))
	}
	// A drill that says it finished has to say when, or nothing can tell how
	// old the evidence is, and age is half of what this engine reads it for.
	if record.Status != DrillRunning && record.FinishedAt == nil {
		return fmt.Errorf("a drill that has finished has to say when it finished")
	}
	if record.FinishedAt != nil && record.FinishedAt.Before(record.StartedAt) {
		return fmt.Errorf("a drill cannot finish before it started")
	}
	if len(record.Checks) > maxDrillChecks {
		return fmt.Errorf("a drill record carries at most %d checks", maxDrillChecks)
	}
	if len(record.Seconds) > maxDrillStages {
		return fmt.Errorf("a drill record times at most %d stages", maxDrillStages)
	}
	for stage, seconds := range record.Seconds {
		if seconds < 0 {
			return fmt.Errorf("the %s stage of a drill took %v seconds, which is not a length of time", clipDrillText(stage), seconds)
		}
	}
	if record.DataBytes < 0 {
		return fmt.Errorf("a drill cannot have restored %d bytes", record.DataBytes)
	}
	for _, check := range record.Checks {
		if strings.TrimSpace(check.Check) == "" {
			return fmt.Errorf("a drill record carries a check with no name")
		}
		// Every check says what it proves. A check with no detail is a
		// true-or-false nobody can read, and this product's whole claim is
		// that each answer says what it does and does not show.
		if strings.TrimSpace(check.Detail) == "" {
			return fmt.Errorf("the check %q says nothing about what it proves", clipDrillText(check.Check))
		}
	}
	// A time in the future is a clock that is wrong, and a drill dated ahead
	// would stay "current" past the day it stopped being evidence.
	if record.StartedAt.After(time.Now().UTC().Add(drillFutureAllowance)) {
		return fmt.Errorf("a drill record is dated in the future")
	}
	return nil
}

// drillFutureAllowance is how far ahead of this server a host's clock may be
// before its drill is refused. The same allowance the protection reports use.
const drillFutureAllowance = 5 * time.Minute

func clipDrillText(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, value)
	if len(value) <= 120 {
		return value
	}
	return value[:117] + "..."
}
