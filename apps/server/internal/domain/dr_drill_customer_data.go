package domain

import (
	"fmt"
	"strings"
)

// Customer information in a test, and why this product does not decide whether
// a restore drill is one.
//
// 전자금융감독규정 제13조제1항제8호 forbids using 이용자 정보 -- customer
// information -- in a test, and allows it in two narrow cases: a corporate
// customer's information where that customer has consented in the way the
// 금융감독원장 prescribes, and a case such as load testing where its use is
// unavoidable, where the information has to be converted before use and deleted
// the moment the test ends. The article beside it, 제13조제1항제7호, obliges the
// same institution to verify its important backup data periodically -- which is
// what a restore drill does.
//
// A restore drill restores the real thing. Nothing is converted, because a
// converted copy would not prove the backup restores; it is deleted when the
// drill finishes, and the drill proves that it was. So whether a drill is a
// test under 제8호, or the verification 제7호 obliges, or both, is a reading of
// the rule that binds the customer and is settled between them and their
// regulator.
//
// This product does not settle it. What it does is make sure the question was
// asked of the right person at the right moment: before a drill on a group
// following the finance profile is requested, the rule is shown in plain words
// and the person asking records, in their own words, on what basis the drill is
// allowed. That answer is kept on the run, on the drill record and in the audit
// log, and it is never read, scored or validated here -- a product that graded
// the answer would be deciding the thing it has just said it must not decide.

// DrillCustomerDataArticle is the article, cited the way every other citation
// in this product is.
const DrillCustomerDataArticle = "제13조제1항제8호"

// DrillCustomerDataRule is the rule in plain words, as the console and the API
// show it before a drill is asked for. It says what the rule forbids, what it
// allows, what a drill actually does, and who decides -- in that order, because
// an operator reads the first line and acts on the last.
const DrillCustomerDataRule = "전자금융감독규정 제13조제1항제8호 forbids using customer information in a test. " +
	"It allows two exceptions: a corporate customer's information where that customer has consented as the 금융감독원장 prescribes, " +
	"and a case such as load testing where the use is unavoidable, where the information must be converted before use and deleted the moment the test ends. " +
	"A restore drill restores real customer data onto a host, unconverted, and deletes it when the drill finishes. " +
	"제13조제1항제7호 of the same article obliges this institution to verify its important backup data periodically, which is what a drill does. " +
	"Whether a restore drill is a test under 제8호 is for this customer and their regulator to decide, and KloudView does not decide it: " +
	"record below, in your own words, on what basis this drill is allowed, and that answer is kept with the drill."

// DrillCustomerDataRuleKorean is the same, for the Korean console. Both are
// shown verbatim; neither is generated from the other.
const DrillCustomerDataRuleKorean = "전자금융감독규정 제13조제1항제8호는 테스트 시 이용자 정보 사용을 금지합니다. " +
	"예외는 두 가지입니다. 법인인 이용자 정보로서 금융감독원장이 정하는 바에 따라 이용자의 동의를 얻은 경우, " +
	"그리고 부하 테스트 등 이용자 정보의 사용이 불가피한 경우로서 이용자 정보를 변환하여 사용하고 테스트 종료 즉시 삭제하는 경우입니다. " +
	"복원 훈련은 실제 이용자 정보를 변환 없이 호스트에 복원하며, 훈련이 끝나면 삭제합니다. " +
	"제13조제1항제7호는 주요 백업 전산자료를 정기적으로 검증하도록 의무화하고 있으며, 복원 훈련이 하는 일이 그것입니다. " +
	"복원 훈련이 제8호의 테스트에 해당하는지는 해당 금융회사와 감독기관이 판단할 사항이며 KloudView는 판단하지 않습니다. " +
	"이 훈련이 어떤 근거로 허용되는지 직접 적어 주십시오. 적어 주신 내용은 훈련 기록에 그대로 남습니다."

// MaxDrillCustomerDataBasis bounds the recorded answer. It goes into a record
// that travels to a console and into an audit entry, and a basis is a sentence
// or two naming a decision, not a document.
const MaxDrillCustomerDataBasis = 1000

// DrillCustomerDataBasisRefusal is why a run that would start a drill on a
// group following the finance profile cannot be asked for yet, or "" when it
// can. The refusal carries the rule itself, because a message that said only
// "customerDataBasis is required" would send an operator to look the rule up,
// and the point of asking is that they read it first.
//
// profileID is the profile the group pinned; basis is what the person
// recorded. A group on any other profile is not asked, because 전자금융감독규정
// binds its own readers and nobody else -- the same rule every other citation
// in this product follows.
func DrillCustomerDataBasisRefusal(profileID, basis string) string {
	if !DrillCustomerDataBasisRequired(profileID) {
		return ""
	}
	if strings.TrimSpace(basis) == "" {
		return "this procedure restores a copy of real customer data onto a host, and the group it is about follows " +
			documentFinance + ". " + DrillCustomerDataRule
	}
	if len(basis) > MaxDrillCustomerDataBasis {
		return fmt.Sprintf("the basis recorded for restoring customer data is longer than %d characters", MaxDrillCustomerDataBasis)
	}
	return ""
}

// DrillCustomerDataBasisRequired reports whether a group on this profile is
// asked for one.
func DrillCustomerDataBasisRequired(profileID string) bool {
	return profileID == ProfileFinance
}

// DrillGroupsInProcedure is every protection group a procedure's drill steps
// name, in the order they appear and without repeats. A drill step carries the
// group it is evidence about as a parameter, which is what makes it possible to
// ask about the group's own profile before the run starts rather than after the
// data is on the host.
func DrillGroupsInProcedure(steps []RunbookStep) []string {
	var groups []string
	for _, step := range steps {
		if RunStepKind(step) != RunStepAction || step.Operation != DrillStartAction {
			continue
		}
		group := strings.TrimSpace(step.Parameters["group"])
		if group == "" {
			continue
		}
		found := false
		for _, already := range groups {
			if already == group {
				found = true
			}
		}
		if !found {
			groups = append(groups, group)
		}
	}
	return groups
}
