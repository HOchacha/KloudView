package api

import (
	"context"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// This file is the boundary between the readiness engine and everyone who
// reads it. The engine judges a group whole; a reader is shown that same
// verdict with the findings about nodes outside their scope removed, and is
// told in words that part of the reason is theirs to ask someone else about.

// readinessStore is where each group's verdict is kept. A server with no
// database gets store.NewMemoryReadiness, which answers the routes and loses
// the dedupe state on the next stop; a production server is wired in main.go to
// (*store.Postgres).Readiness().
type readinessStore interface {
	SaveGroupReadiness(ctx context.Context, incoming domain.GroupReadiness) (store.ReadinessSave, error)
	GroupReadinessRows(ctx context.Context, groupIDs []string) ([]domain.GroupReadiness, error)
	GroupReadinessHistory(ctx context.Context, groupID string, from, to time.Time) (store.ReadinessHistory, error)
	DeleteGroupReadiness(ctx context.Context, groupID string) error
}

// WithReadiness supplies the store each group's verdict is kept in.
func (s *Server) WithReadiness(readiness readinessStore) *Server {
	s.readiness = readiness
	return s
}

// drSheetStore is where the daily snapshots are kept. Nil on a server with no
// database: a DR sheet is the signed record of a day and must outlive a
// restart.
type drSheetStore interface {
	SaveDRSheet(ctx context.Context, sheet store.DRSheet) error
	DRSheet(ctx context.Context, date string) (store.DRSheet, bool, error)
	ListDRSheets(ctx context.Context, limit int) ([]store.DRSheetSummary, error)
	GroupDRSheetDays(ctx context.Context, groupID, from, to string) ([]store.DRSheetDay, error)
	ConfirmDRSheet(ctx context.Context, date string, generatedAt time.Time, confirmation domain.JudgementConfirmation) error
}

// WithDRSheets supplies the store the daily DR sheets are kept in.
func (s *Server) WithDRSheets(sheets drSheetStore) *Server {
	s.drSheets = sheets
	return s
}

// readinessBasisBody is what makes a rule more than this product's opinion. A
// rule with no document behind it is this product's own and says so with
// productRule rather than by arriving as an empty object: a client reading {}
// cannot tell a product rule from a field that failed to encode, and the one
// thing this boundary must never do is look like a bug where it is making a
// claim about authority.
//
// The document is left out rather than filled with a word of this product's
// own, because every client that shows a document shows it verbatim as the
// standard's own name, and "product-rule" in that position would read as the
// name of a standard that does not exist.
type readinessBasisBody struct {
	Document    string `json:"document,omitempty"`
	Article     string `json:"article,omitempty"`
	ProductRule bool   `json:"productRule,omitempty"`
}

func readinessBasisBodies(basis []domain.ReadinessBasis) []readinessBasisBody {
	bodies := make([]readinessBasisBody, 0, len(basis))
	for _, one := range basis {
		bodies = append(bodies, readinessBasisBody{
			Document: one.Document, Article: one.Article, ProductRule: one.ProductRule(),
		})
	}
	return bodies
}

// readinessFindingBody is one rule that fired, as a reader is shown it.
type readinessFindingBody struct {
	Code     string                     `json:"code"`
	Event    domain.RecoveryEvent       `json:"event"`
	Item     domain.ReadinessItem       `json:"item"`
	Verdict  domain.ReadinessVerdict    `json:"verdict"`
	Subject  string                     `json:"subject,omitempty"`
	Reason   string                     `json:"reason"`
	Figures  map[string]int64           `json:"figures,omitempty"`
	NextStep string                     `json:"nextStep"`
	Basis    []readinessBasisBody       `json:"basis"`
	Evidence []domain.ReadinessEvidence `json:"evidence"`
	Since    *time.Time                 `json:"since,omitempty"`
}

type readinessItemBody struct {
	Item     domain.ReadinessItem    `json:"item"`
	Verdict  domain.ReadinessVerdict `json:"verdict"`
	Findings []readinessFindingBody  `json:"findings"`
}

type readinessEventBody struct {
	Event   domain.RecoveryEvent    `json:"event"`
	Verdict domain.ReadinessVerdict `json:"verdict"`
	Items   []readinessItemBody     `json:"items"`
}

type readinessUncheckedBody struct {
	Code  string               `json:"code"`
	Text  string               `json:"text"`
	Basis []readinessBasisBody `json:"basis"`
}

// groupReadinessBody is one group's verdict as one reader may see it.
//
// The verdict and every event and item verdict are the stored ones, judged over
// the whole group. A reader who may not see every node is shown the real
// verdict with the findings naming those nodes removed, counted in
// HiddenFindings, and FullyVisible false. Showing such a reader a better
// verdict than the real one -- the verdict of the part they happen to be
// allowed to see -- would be a false ready, which is the worst thing this
// product can do.
type groupReadinessBody struct {
	GroupID   string                  `json:"groupId"`
	GroupName string                  `json:"groupName"`
	Verdict   domain.ReadinessVerdict `json:"verdict"`
	// EvaluatedAt and Since are absent on a group the job has not reached: a
	// zero time would read on a screen as a judgement made in the year one.
	EvaluatedAt    *time.Time               `json:"evaluatedAt,omitempty"`
	Since          *time.Time               `json:"since,omitempty"`
	FullyVisible   bool                     `json:"fullyVisible"`
	HiddenFindings int                      `json:"hiddenFindings"`
	Events         []readinessEventBody     `json:"events"`
	NotChecked     []readinessUncheckedBody `json:"notChecked"`
	// Due is every obligation that falls due again and when. It is on the
	// verdict and not inside a finding because a group that is ready still has
	// to know when its next switchover drill is. It names no node, so there is
	// nothing in it a scoped reader may not see.
	Due []readinessDueBody `json:"due"`
	// Status is store.ReadinessEvaluated or store.ReadinessAwaitingEvaluation.
	Status string `json:"status"`
}

// awaitingReadiness is a group the evaluation job has not reached yet. Its
// verdict is unknown rather than absent, so a client that shows whatever
// verdict arrives cannot show a group nobody has judged as one somebody has.
func awaitingReadiness(group domain.ProtectionGroup) groupReadinessBody {
	return groupReadinessBody{
		GroupID: group.ID, GroupName: group.Name, Verdict: domain.ReadinessUnknown,
		FullyVisible: true, Events: []readinessEventBody{}, NotChecked: []readinessUncheckedBody{},
		Due: []readinessDueBody{}, Status: store.ReadinessAwaitingEvaluation,
	}
}

// visibleReadiness is one stored verdict as this reader may see it. visible
// answers for one node at a time with the whole fleet's scopes already
// resolved, so a list of groups resolves them once rather than once per group.
func visibleReadiness(stored domain.GroupReadiness, visible func(string) bool) groupReadinessBody {
	evaluatedAt, since := stored.EvaluatedAt, stored.Since
	body := groupReadinessBody{
		GroupID: stored.GroupID, GroupName: stored.GroupName, Verdict: stored.Verdict,
		EvaluatedAt: &evaluatedAt, Since: &since,
		Events: make([]readinessEventBody, 0, len(stored.Events)),
		Status: store.ReadinessEvaluated,
	}
	for _, event := range stored.Events {
		shown := readinessEventBody{Event: event.Event, Verdict: event.Verdict, Items: make([]readinessItemBody, 0, len(event.Items))}
		for _, item := range event.Items {
			answer := readinessItemBody{Item: item.Item, Verdict: item.Verdict, Findings: []readinessFindingBody{}}
			for _, finding := range item.Findings {
				if readinessFindingHidden(finding, visible) {
					body.HiddenFindings++
					continue
				}
				answer.Findings = append(answer.Findings, readinessFindingBody{
					Code: finding.Code, Event: finding.Event, Item: finding.Item, Verdict: finding.Verdict,
					Subject: finding.Subject, Reason: finding.Reason, Figures: finding.Figures,
					NextStep: finding.NextStep, Basis: readinessBasisBodies(finding.Basis),
					Evidence: finding.Evidence, Since: finding.Since,
				})
			}
			shown.Items = append(shown.Items, answer)
		}
		body.Events = append(body.Events, shown)
	}
	body.NotChecked = make([]readinessUncheckedBody, 0, len(stored.NotChecked))
	for _, unchecked := range stored.NotChecked {
		body.NotChecked = append(body.NotChecked, readinessUncheckedBody{
			Code: unchecked.Code, Text: unchecked.Text, Basis: readinessBasisBodies(unchecked.Basis),
		})
	}
	body.Due = make([]readinessDueBody, 0, len(stored.Due))
	for _, due := range stored.Due {
		body.Due = append(body.Due, readinessDueBodyOf(due))
	}
	body.FullyVisible = body.HiddenFindings == 0
	return body
}

// readinessDueBody is one obligation that falls due again, as the API gives
// it. Its basis goes through readinessBasisBodies like every other citation on
// this page, so a reader of the sheet and a reader of a finding are shown the
// clause the same way.
type readinessDueBody struct {
	Code     string               `json:"code"`
	Every    string               `json:"every"`
	Text     string               `json:"text"`
	LastAt   *time.Time           `json:"lastAt,omitempty"`
	DueAt    *time.Time           `json:"dueAt,omitempty"`
	Overdue  bool                 `json:"overdue"`
	DaysLeft *int                 `json:"daysLeft,omitempty"`
	Basis    []readinessBasisBody `json:"basis"`
}

func readinessDueBodyOf(due domain.ReadinessDue) readinessDueBody {
	return readinessDueBody{
		Code: due.Code, Every: due.Every, Text: due.Text, LastAt: due.LastAt, DueAt: due.DueAt,
		Overdue: due.Overdue, DaysLeft: due.DaysLeft, Basis: readinessBasisBodies(due.Basis),
	}
}

// readinessFindingHidden says whether a finding is about a node this reader may
// not see. It reads the evidence's node ids and never the prose: every finding
// that names a node in its subject or its reason carries that node's id in its
// evidence, which the engine guarantees and its own test holds it to, so this
// is the one field that can answer without parsing a sentence.
//
// One piece of evidence naming a hidden node hides the whole finding. A finding
// is one fact about one thing, and keeping it with that node's evidence taken
// out would leave the node's name in the subject and the reason.
func readinessFindingHidden(finding domain.ReadinessFinding, visible func(string) bool) bool {
	for _, piece := range finding.Evidence {
		if piece.NodeID != "" && !visible(piece.NodeID) {
			return true
		}
	}
	return false
}

// readinessVerdictCounts tallies the groups shown, by verdict, with every
// verdict present so a client reads a zero rather than a missing key.
func readinessVerdictCounts(groups []groupReadinessBody) map[domain.ReadinessVerdict]int {
	counts := map[domain.ReadinessVerdict]int{}
	for _, verdict := range domain.ReadinessVerdicts {
		counts[verdict] = 0
	}
	for _, group := range groups {
		counts[group.Verdict]++
	}
	return counts
}
