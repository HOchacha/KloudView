package api

import (
	"fmt"
	"strings"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// drillCustomerDataRefusals is why a procedure that starts a restore drill
// cannot be asked for yet, where the group it is evidence about follows a
// profile whose rules speak about customer information in a test.
//
// It is read on the dry run as well as on the request, which is the point: the
// console calls the dry run to show what a procedure would do, so the rule is
// on the screen in plain words before anybody asks for the drill, and the
// person records their basis in the same place they type their reason.
//
// The group's own profile decides whether the question is asked -- not the
// node, not the procedure, not a setting. 전자금융감독규정 binds the institutions
// it names, and a group following the general profile is not one of them.
func (s *Server) drillCustomerDataRefusals(runbook domain.Runbook, basis string) []runRefusal {
	refusals := []runRefusal{}
	for _, groupID := range domain.DrillGroupsInProcedure(runbook.Steps) {
		group, found := s.store.ProtectionGroup(groupID)
		if !found {
			// A drill writes a copy of real customer data onto a host. If
			// nothing here can say which rules the group it is evidence about
			// follows, the answer is not to assume the lenient ones.
			refusals = append(refusals, runRefusal{
				Limit: "drill_customer_data",
				Reason: fmt.Sprintf("this procedure restores a copy of real customer data for group %s, and no such protection group is in this installation, "+
					"so nothing here can say which rules it is held to", groupID),
			})
			continue
		}
		if reason := domain.DrillCustomerDataBasisRefusal(group.ProfileID, basis); reason != "" {
			refusals = append(refusals, runRefusal{
				Limit:  "drill_customer_data",
				Reason: fmt.Sprintf("%s (%s)", reason, group.Name),
			})
		}
	}
	return refusals
}

// runRequestedEvidence is what the record of a request says, which is the
// reason given and, where one was asked for, the basis recorded for restoring
// a copy of real customer data. Both travel into the run's timeline and into
// the audit log: a question this product refused to answer is worth nothing if
// the answer somebody did give is not kept beside the thing it allowed.
func runRequestedEvidence(run domain.RunbookRun) string {
	if strings.TrimSpace(run.CustomerDataBasis) == "" {
		return run.Reason
	}
	return run.Reason + "; customer data basis (" + domain.DrillCustomerDataArticle + "): " + run.CustomerDataBasis
}
