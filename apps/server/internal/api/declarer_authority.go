package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Who may declare a disaster, and what a declaration would reach.
//
// Declaring one is the next item; this is the control around it. Three rules,
// and each exists because of a way the control would otherwise be worth
// nothing:
//
//   - Changing the list, a node's management controller, a group's traffic
//     settings or any credential reference needs its own grant. Without that,
//     anybody who may correct a group's description may decide which server
//     gets switched off.
//   - Nobody puts themselves on the list, through a team or otherwise. That is
//     what makes "add yourself and declare alone" have no first step, and it
//     binds the administrator too: a rule the account everybody uses on the day
//     can walk round is not a rule.
//   - Whoever is on the list has to still be on it, and still be working here,
//     at the moment they declare. A list is written months before the day.

// protectionGroupResource is the permission resource a group's record lives
// under, named once so the fencing routes and the group routes cannot drift.
const protectionGroupResource = "protection-groups"

// declarerStanding is one declarer and whether they could declare right now.
type declarerStanding struct {
	Kind domain.PrincipalKind `json:"kind"`
	ID   string               `json:"id"`
	// Name is what an operator calls them, so a list is readable without
	// resolving every id.
	Name string `json:"name"`
	// MayDeclare is whether this principal could declare at this moment, and
	// Reason why not when they could not.
	MayDeclare bool   `json:"mayDeclare"`
	Reason     string `json:"reason,omitempty"`
	// Members is who a team could field, which is the part a person reading a
	// list of teams actually needs.
	Members []string `json:"members,omitempty"`
}

// declarerListBody is who may declare for one group, as the API answers it.
type declarerListBody struct {
	GroupID   string             `json:"groupId"`
	GroupName string             `json:"groupName"`
	Declarers []declarerStanding `json:"declarers"`
	// Nobody is true when the list is empty or nobody on it could declare
	// today. It is a field rather than something a reader works out, because
	// this is the sentence the console has to put in front of somebody.
	Nobody bool `json:"nobody"`
	// Authority names the grant these changes need, so a console can say what
	// to ask for.
	Authority string `json:"authority"`
}

func (s *Server) listGroupDeclarers(w http.ResponseWriter, r *http.Request) {
	group, ok := s.store.ProtectionGroup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "protection group not found")
		return
	}
	if !s.authorizeConfiguredScope(r, protectionGroupResource, "read", "", group.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "protection group scope is not assigned")
		return
	}
	body := declarerListBody{GroupID: group.ID, GroupName: group.Name, Declarers: []declarerStanding{}, Authority: domain.DeclareAuthority}
	anybody := false
	for _, declarer := range group.Declarers {
		standing := s.declarerStanding(declarer)
		anybody = anybody || standing.MayDeclare
		body.Declarers = append(body.Declarers, standing)
	}
	body.Nobody = !anybody
	writeJSON(w, http.StatusOK, body)
}

// declarerStanding is where one principal stands at this moment.
func (s *Server) declarerStanding(declarer domain.Principal) declarerStanding {
	standing := declarerStanding{Kind: declarer.Kind, ID: declarer.ID, Name: declarer.ID}
	if declarer.Kind == domain.PrincipalTeam {
		team, ok := s.store.Team(declarer.ID)
		if !ok {
			standing.Reason = "this team is no longer in KloudView, so nobody on it can declare"
			return standing
		}
		standing.Name = team.Name
		for _, member := range team.MemberIDs {
			if user, ok := s.store.User(member); ok && userActive(user) {
				standing.Members = append(standing.Members, member)
			}
		}
		if len(standing.Members) == 0 {
			standing.Reason = fmt.Sprintf("%s has nobody who could declare: every member is gone or disabled", team.Name)
			return standing
		}
		standing.MayDeclare = true
		return standing
	}
	user, ok := s.store.User(declarer.ID)
	if !ok {
		standing.Reason = "this account is no longer in KloudView"
		return standing
	}
	if user.DisplayName != "" {
		standing.Name = user.DisplayName
	}
	if !userActive(user) {
		standing.Reason = fmt.Sprintf("this account is disabled, so %s cannot declare until it is enabled again", standing.Name)
		return standing
	}
	standing.MayDeclare = true
	return standing
}

// userActive is what the rest of the product means by an account somebody can
// still sign in with. An empty status is an account written before the field
// existed, which is active.
func userActive(user domain.User) bool {
	return user.Status == "" || user.Status == "active"
}

// signedInUser is the account behind a request. It exists because the two are
// not the same string and reading them as though they were is how this whole
// control came to be worth nothing: a session carries a username, and a
// declarer list names accounts by id, which for an account made through the API
// is "user-" and a timestamp. Comparing one with the other, the rule that
// nobody adds themselves never fired, and the check at the moment of a
// declaration would have refused everybody.
//
// Every comparison between a person and a principal goes through here.
func (s *Server) signedInUser(r *http.Request) (domain.User, bool) {
	return s.userNamed(s.subjectFromRequest(r))
}

// userNamed resolves whatever a caller is known by -- a username, or an id --
// to the account itself. Both are accepted because a subject reaches this
// product as a session username, while the seeded administrator and this
// product's own tests have historically used the id, and a control that
// silently fails for one of them is the fault this function was written to fix.
func (s *Server) userNamed(subject string) (domain.User, bool) {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return domain.User{}, false
	}
	if user, ok := s.store.UserByUsername(subject); ok {
		return user, true
	}
	return s.store.User(subject)
}

// mayDeclare is the check the moment a declaration is made: is this person
// still on this group's list, and are they still working here. It is exported
// to the rest of the package rather than to the API, because the declaration
// itself is the next item and this is the half of it that belongs here.
//
// Nothing in the product calls it yet, so its only exercise is its tests. The
// declaration item should call THIS and not write the check again: the subject
// on a request is a username and a declarer list names accounts by id, and
// reading one as the other is the fault that made this whole control worth
// nothing once already.
func (s *Server) mayDeclare(group domain.ProtectionGroup, subject string) (bool, string) {
	if strings.TrimSpace(subject) == "" {
		return false, "nobody is signed in"
	}
	user, ok := s.userNamed(subject)
	if !ok {
		return false, fmt.Sprintf("%s is no longer an account in KloudView", subject)
	}
	if !userActive(user) {
		return false, fmt.Sprintf("%s is disabled", subject)
	}
	for _, declarer := range group.Declarers {
		if s.principalCovers(declarer, user.ID) {
			return true, ""
		}
	}
	return false, fmt.Sprintf("%s is not on %s's list of people who may declare a disaster", subject, group.Name)
}

// principalCoversRequester reports whether a principal speaks for the person
// making this request, under either identity they are known by.
func (s *Server) principalCoversRequester(principal domain.Principal, r *http.Request) bool {
	subject := s.subjectFromRequest(r)
	if subject != "" && s.principalCovers(principal, subject) {
		return true
	}
	if user, ok := s.userNamed(subject); ok {
		return s.principalCovers(principal, user.ID)
	}
	return false
}

// principalCovers reports whether a principal speaks for one account: the
// account itself, or a team it is a member of. userID is an account id, never a
// username -- see signedInUser for why that distinction is load-bearing.
func (s *Server) principalCovers(principal domain.Principal, userID string) bool {
	if userID == "" {
		return false
	}
	if principal.Kind == domain.PrincipalTeam {
		team, ok := s.store.Team(principal.ID)
		return ok && slices.Contains(team.MemberIDs, userID)
	}
	return principal.ID == userID
}

// ---- the gate on a write ----

// declarerChangeRefused is why a write to a group's declarers may not go
// through, empty where it may. It is called from the group's own create and
// update, which is the only place the list can change.
//
// Both halves are here together on purpose: the grant and the self-addition
// rule are one question -- "may this person make this change to this list" --
// and splitting them would let a later caller ask one and forget the other.
func (s *Server) declarerChangeRefused(r *http.Request, before, after []domain.Principal, tags map[string]string) string {
	added := addedPrincipals(before, after)
	removed := addedPrincipals(after, before)
	if len(added) == 0 && len(removed) == 0 {
		return ""
	}
	if !s.authorizeConfiguredScope(r, protectionGroupResource, domain.DeclareAuthority, "", tags) {
		return fmt.Sprintf("changing who may declare a disaster needs the %s grant on %s, which is separate from editing the group",
			domain.DeclareAuthority, protectionGroupResource)
	}
	// Every identity this request could be on the list under: the name it
	// signed in with, and the id of the account behind that name, which a
	// declarer list is written in and which for an account made through the API
	// is "user-" and a timestamp. Matching only one of the two is how this rule
	// came to never fire.
	//
	// An unresolvable subject is not refused outright: it cannot be on a
	// declarer list, which names accounts, and mayDeclare refuses it at the
	// moment of a declaration for the same reason. There is no "add yourself
	// and declare alone" for somebody who can never declare.
	for _, principal := range added {
		if !s.principalCoversRequester(principal, r) {
			continue
		}
		if principal.Kind == domain.PrincipalTeam {
			name := principal.ID
			if team, ok := s.store.Team(principal.ID); ok {
				name = fmt.Sprintf("%s (%s)", team.Name, principal.ID)
			}
			return fmt.Sprintf("you cannot add yourself to the list of people who may declare a disaster, and %s is a team you are in. Ask somebody else with the %s grant to add it",
				name, domain.DeclareAuthority)
		}
		return fmt.Sprintf("you cannot add yourself to the list of people who may declare a disaster. Ask somebody else with the %s grant to add you",
			domain.DeclareAuthority)
	}
	return ""
}

// addedPrincipals is what is in after and not in before.
func addedPrincipals(before, after []domain.Principal) []domain.Principal {
	held := make(map[string]bool, len(before))
	for _, principal := range before {
		held[string(principal.Kind)+"|"+principal.ID] = true
	}
	added := []domain.Principal{}
	for _, principal := range after {
		if !held[string(principal.Kind)+"|"+principal.ID] {
			added = append(added, principal)
		}
	}
	return added
}

// ---- the record ----

// recordAuthorityChange writes one change to anything a declaration would
// reach, field by field. It is a separate audit action from the group's own,
// because an examiner asks about this list and these controllers first and
// should not have to read every description change to find them.
func (s *Server) recordAuthorityChange(r *http.Request, kind, target string, before, after map[string]json.RawMessage) {
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(), Actor: s.subjectFromRequest(r),
		Action: domain.AuditDeclareAuthority, Target: r.URL.Path, Result: "succeeded", SourceIP: r.RemoteAddr,
		Metadata: map[string]string{
			"scope": r.Header.Get("X-KloudView-Scope"), "authorityKind": kind, "subjectOf": target,
			"fields": plainJSON(diffFields(before, after)),
		},
	})
}

// recordAuthorityRefused writes down a change to who may declare a disaster
// that this server would not make, and why.
//
// The ordinary request log already carries a 403 against the URL, which tells
// an examiner that somebody was refused something and nothing more. An attempt
// to put yourself on the list of people who may declare a disaster is the one
// an examiner asks about first, so it is recorded under the same action as a
// change that succeeded and is found by looking for the action rather than by
// inferring it from a status code.
func (s *Server) recordAuthorityRefused(r *http.Request, kind, target, reason string) {
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(), Actor: s.subjectFromRequest(r),
		Action: domain.AuditDeclareAuthority, Target: r.URL.Path, Result: "refused", SourceIP: r.RemoteAddr,
		Metadata: map[string]string{
			"scope": r.Header.Get("X-KloudView-Scope"), "authorityKind": kind, "subjectOf": target,
			"refusal": auditCut(reason, runEvidenceLimit),
		},
	})
}

// declarerAuditFields is a group's declarers as the audit log keeps them: the
// list, in a fixed order, so a change reads as a change and not as a reorder.
func declarerAuditFields(declarers []domain.Principal) map[string]json.RawMessage {
	named := make([]string, 0, len(declarers))
	for _, declarer := range declarers {
		named = append(named, string(declarer.Kind)+"|"+declarer.ID)
	}
	slices.Sort(named)
	return map[string]json.RawMessage{"declarers": json.RawMessage(plainJSON(named))}
}
