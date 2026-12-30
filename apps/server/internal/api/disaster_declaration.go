package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// Declaring a disaster.
//
// A failover is not something a screen starts. One person who is on this
// group's own list declares that its site or its server is lost, saying what
// they saw and why; a second person approves; and only then may the procedure
// be started, within a window short enough that the approver was looking at the
// same evidence. Everything here exists to keep those two people two people.
//
// The list is checked at the moment of the declaration and again at the moment
// of the approval, with mayDeclare, which is the same check the declarers
// screen shows. A list is written months before the night it is used, and
// somebody on it may have left.

// declarationStore is where declarations are kept. Nil on a server with no
// database: a declaration authorises a failover against real hosts and must
// outlive a restart, so a server without one refuses to take any rather than
// taking one it might lose.
type declarationStore interface {
	CreateDeclaration(ctx context.Context, declaration domain.DisasterDeclaration) error
	SaveDeclaration(ctx context.Context, declaration domain.DisasterDeclaration, expected time.Time) error
	Declaration(ctx context.Context, id string) (domain.DisasterDeclaration, bool, error)
	LiveDeclaration(ctx context.Context, groupID string) (domain.DisasterDeclaration, bool, error)
	DeclarationForRun(ctx context.Context, runID string) (domain.DisasterDeclaration, bool, error)
	ListDeclarations(ctx context.Context, groupID string, limit int) ([]domain.DisasterDeclaration, error)
	ExpireDeclarations(ctx context.Context, now time.Time) ([]string, error)
}

// WithDeclarations supplies the store disaster declarations are kept in.
func (s *Server) WithDeclarations(declarations declarationStore) *Server {
	s.declarations = declarations
	return s
}

// The two grants a declaration needs. They are two because the whole of this
// step is that one account cannot do both, and a product that guarded them with
// one grant would be relying on nobody holding it twice.
const (
	// declarePermission is making a declaration, and taking one back.
	declarePermission = "declare"
	// approveDeclarationPermission is being the second person. Separate from
	// the approve that signs off a procedure step: approving a step of a
	// recovery somebody already authorised is not authorising the recovery.
	approveDeclarationPermission = "approve-declaration"
)

// declarationBody is one declaration as the API answers it.
type declarationBody struct {
	ID        string `json:"id"`
	GroupID   string `json:"groupId"`
	GroupName string `json:"groupName"`
	// Drill and DrillWords are the same fact twice: the flag a client branches
	// on, and the word every screen, message and record puts in front of a
	// reader. The word is on the record so that no client has to decide how to
	// say it.
	Drill      bool   `json:"drill"`
	DrillWords string `json:"drillWords"`
	Event      string `json:"event"`
	Observed   string `json:"observed"`
	Why        string `json:"why"`
	Status     string `json:"status"`

	Evidence domain.DeclarationEvidence `json:"evidence"`
	Loss     domain.ExpectedLoss        `json:"loss"`
	// EvidenceChanges is what has moved since this declaration was approved,
	// read at the moment of this request. Empty on one nobody has approved.
	EvidenceChanges []declarationChangeBody `json:"evidenceChanges"`

	FenceRequired []string `json:"fenceRequired"`
	TargetIDs     []string `json:"targetIds"`

	DeclaredBy string    `json:"declaredBy"`
	DeclaredAt time.Time `json:"declaredAt"`
	// ExpiresAt is when this stops authorising anything, and SecondsLeft how
	// long that is from now. The second is there because the one question
	// somebody under pressure asks is how long they have, and working it out
	// from two timestamps at three in the morning is how mistakes happen.
	ExpiresAt   time.Time  `json:"expiresAt"`
	SecondsLeft int        `json:"secondsLeft"`
	ApprovedBy  string     `json:"approvedBy,omitempty"`
	ApprovedAt  *time.Time `json:"approvedAt,omitempty"`
	ApprovalWhy string     `json:"approvalWhy,omitempty"`

	WithdrawnBy  string     `json:"withdrawnBy,omitempty"`
	WithdrawnAt  *time.Time `json:"withdrawnAt,omitempty"`
	WithdrawnWhy string     `json:"withdrawnWhy,omitempty"`

	RunID         string     `json:"runId,omitempty"`
	FirstActionAt *time.Time `json:"firstActionAt,omitempty"`

	// MayApprove, MayWithdraw and MayStart are what this person may do with
	// this declaration right now, each with the reason where they may not. They
	// are answered here rather than left to a console, because a console that
	// worked out its own answer would be a second copy of these rules.
	MayApprove      bool   `json:"mayApprove"`
	ApproveRefusal  string `json:"approveRefusal,omitempty"`
	MayWithdraw     bool   `json:"mayWithdraw"`
	WithdrawRefusal string `json:"withdrawRefusal,omitempty"`
	MayStart        bool   `json:"mayStart"`
	StartRefusal    string `json:"startRefusal,omitempty"`

	// Consequences is what approving this declaration means, in plain words,
	// in both languages line for line. It is answered here rather than written
	// by a console, because the one thing that must never differ between two
	// screens is what somebody is agreeing to -- and a drill carries two lines
	// a real declaration does not: that the interruption is real, and that
	// what is written at the recovery site has to be brought back by hand.
	Consequences       []string `json:"consequences"`
	ConsequencesKorean []string `json:"consequencesKorean"`
}

// declarationChangeBody is one fact that moved, in both its words.
type declarationChangeBody struct {
	Subject string `json:"subject"`
	Name    string `json:"name"`
	Was     string `json:"was"`
	Now     string `json:"now"`
	Words   string `json:"words"`
}

func (s *Server) declarationBody(r *http.Request, declaration domain.DisasterDeclaration,
	current domain.DeclarationEvidence, now time.Time) declarationBody {
	body := declarationBody{
		ID: declaration.ID, GroupID: declaration.GroupID, GroupName: declaration.GroupName,
		Drill: declaration.Drill, DrillWords: domain.DrillWords(declaration.Drill),
		Event: declaration.Event, Observed: declaration.Observed, Why: declaration.Why,
		Status: declaration.Status, Evidence: declaration.Evidence, Loss: declaration.Loss,
		EvidenceChanges: []declarationChangeBody{},
		FenceRequired:   declaration.FenceRequired, TargetIDs: declaration.TargetIDs,
		DeclaredBy: declaration.DeclaredBy, DeclaredAt: declaration.DeclaredAt,
		ExpiresAt: declaration.ExpiresAt, ApprovedBy: declaration.ApprovedBy,
		ApprovedAt: declaration.ApprovedAt, ApprovalWhy: declaration.ApprovalWhy,
		WithdrawnBy: declaration.WithdrawnBy, WithdrawnAt: declaration.WithdrawnAt,
		WithdrawnWhy: declaration.WithdrawnWhy, RunID: declaration.RunID,
		FirstActionAt: declaration.FirstActionAt,
	}
	if left := declaration.ExpiresAt.Sub(now); left > 0 {
		body.SecondsLeft = int(left.Round(time.Second).Seconds())
	}
	if body.FenceRequired == nil {
		body.FenceRequired = []string{}
	}
	if body.TargetIDs == nil {
		body.TargetIDs = []string{}
	}
	// What the second person is agreeing to. The member count comes from the
	// group as it stands now rather than from the declaration, because the
	// sentence is about what this approval would do.
	members := len(s.store.ProtectionMembers(declaration.GroupID))
	body.Consequences = domain.DeclarationConsequences(declaration, members)
	body.ConsequencesKorean = domain.DeclarationConsequencesKorean(declaration, members)
	for _, change := range domain.EvidenceChanges(declaration.Evidence, current) {
		body.EvidenceChanges = append(body.EvidenceChanges, declarationChangeBody{
			Subject: change.Subject, Name: change.Name, Was: change.Was, Now: change.Now, Words: change.Words(),
		})
	}
	subject := s.subjectFromRequest(r)
	body.ApproveRefusal = declaration.MayApprove(subject, now)
	body.MayApprove = body.ApproveRefusal == ""
	body.WithdrawRefusal = declaration.MayWithdraw()
	body.MayWithdraw = body.WithdrawRefusal == ""
	body.StartRefusal = declaration.MayStart(now)
	body.MayStart = body.StartRefusal == ""
	return body
}

// declarationRequest is what a person sends to declare one.
type declarationRequest struct {
	Event    string `json:"event"`
	Observed string `json:"observed"`
	Why      string `json:"why"`
	Drill    bool   `json:"drill"`
}

func (s *Server) declareDisaster(w http.ResponseWriter, r *http.Request) {
	if s.declarations == nil {
		writeError(w, http.StatusServiceUnavailable, "no_store",
			"this server has no database, so it cannot keep a declaration. A declaration authorises a failover "+
				"against real hosts and must outlive a restart, so it is refused rather than kept somewhere it "+
				"could be lost")
		return
	}
	group, ok := s.store.ProtectionGroup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "protection group not found")
		return
	}
	if !s.authorizeConfiguredScope(r, protectionGroupResource, declarePermission, "", group.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "protection group scope is not assigned")
		return
	}
	var request declarationRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
		return
	}
	subject := s.subjectFromRequest(r)
	// The list is read at this moment and not when the group was written. A
	// declarer who has left, or whose account is disabled, is not a declarer,
	// and this is the one check that would otherwise be months out of date.
	if allowed, reason := s.mayDeclare(group, subject); !allowed {
		writeError(w, http.StatusForbidden, "not_a_declarer", reason)
		return
	}
	now := time.Now().UTC()
	event := strings.TrimSpace(request.Event)
	facts := s.readGroupFacts(r.Context(), group, planKindFor(event), now)
	declaration := domain.DisasterDeclaration{
		ID: fmt.Sprintf("decl-%d", now.UnixNano()), GroupID: group.ID, GroupName: group.Name,
		Drill: request.Drill, Event: event,
		Observed: strings.TrimSpace(request.Observed), Why: strings.TrimSpace(request.Why),
		Evidence: facts.evidence, Loss: facts.loss,
		Status: domain.DeclarationDeclared, DeclaredBy: subject, DeclaredAt: now,
		ExpiresAt: now.Add(domain.DeclarationApprovalValidity), UpdatedAt: now,
	}
	// What the failover would act on, and what it would have to fence, pinned
	// now. A declaration that only named the group would authorise whatever the
	// group happened to say when somebody started the run.
	plan := domain.BuildFailoverPlan(s.planInput(r.Context(), facts, planKindFor(declaration.Event)))
	declaration.FenceRequired, declaration.TargetIDs = plan.FenceRequired, plan.TargetIDs
	if err := domain.CheckDeclaration(declaration); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_declaration", err.Error())
		return
	}
	if !plan.Fenceable {
		writeError(w, http.StatusConflict, "cannot_be_fenced", plan.NotFenceable)
		return
	}
	if err := s.declarations.CreateDeclaration(r.Context(), declaration); err != nil {
		if errors.Is(err, store.ErrDeclarationExists) {
			s.writeLiveDeclarationConflict(w, r, group, now)
			return
		}
		writeError(w, http.StatusInternalServerError, "store_error", "the declaration could not be stored")
		return
	}
	s.recordDeclaration(r, declaration, "declared", "")
	writeJSON(w, http.StatusCreated, s.declarationBody(r, declaration, facts.evidence, now))
}

// writeLiveDeclarationConflict tells a second declarer whose declaration
// already stands, which is the only useful thing to say: two people declaring
// the same disaster in the same minute is the ordinary case, and the second one
// needs to go and approve the first rather than try again.
func (s *Server) writeLiveDeclarationConflict(w http.ResponseWriter, r *http.Request,
	group domain.ProtectionGroup, now time.Time) {
	live, found, err := s.declarations.LiveDeclaration(r.Context(), group.ID)
	if err != nil || !found {
		writeError(w, http.StatusConflict, "already_declared",
			fmt.Sprintf("%s already has a declaration that still stands", group.Name))
		return
	}
	writeError(w, http.StatusConflict, "already_declared", fmt.Sprintf(
		"%s declared this at %s and it still stands, as %s. If you agree with it, approve it rather than "+
			"declaring again: that is what makes this two people",
		live.DeclaredBy, live.DeclaredAt.UTC().Format(time.RFC3339), live.Status))
}

// approvalRequest is the second person's word.
type approvalRequest struct {
	Why string `json:"why"`
	// Acknowledged is the loss figure the approver says they read, in seconds,
	// or -1 where the page said it could not be known. It is required, and it
	// is checked against what the declaration actually says: an approval is
	// only an approval of a known loss if the approver was shown that loss.
	Acknowledged *int `json:"acknowledgedLossSeconds"`
}

func (s *Server) approveDeclaration(w http.ResponseWriter, r *http.Request) {
	declaration, ok := s.loadDeclaration(w, r)
	if !ok {
		return
	}
	group, found := s.store.ProtectionGroup(declaration.GroupID)
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "protection group not found")
		return
	}
	if !s.authorizeConfiguredScope(r, protectionGroupResource, approveDeclarationPermission, "", group.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "protection group scope is not assigned")
		return
	}
	subject := s.subjectFromRequest(r)
	if allowed, reason := s.mayDeclare(group, subject); !allowed {
		writeError(w, http.StatusForbidden, "not_a_declarer",
			"the second person has to be somebody who could have declared this themselves. "+reason)
		return
	}
	var request approvalRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
		return
	}
	now := time.Now().UTC()
	if refusal := declaration.MayApprove(subject, now); refusal != "" {
		writeError(w, http.StatusConflict, "cannot_approve", refusal)
		return
	}
	if strings.TrimSpace(request.Why) == "" {
		writeError(w, http.StatusBadRequest, "fields_required",
			"say why you agree. An approval with no words is a second button press and not a second judgement")
		return
	}
	// Say what is lost, and be sure the approver read it. The figure they send
	// back is the figure the page showed them; if the two no longer agree, the
	// evidence moved while they were reading and they are approving something
	// else.
	if refusal := lossAcknowledgement(declaration.Loss, request.Acknowledged); refusal != "" {
		writeError(w, http.StatusConflict, "loss_not_acknowledged", refusal)
		return
	}
	previous := declaration.UpdatedAt
	approved := now
	declaration.Status, declaration.ApprovedBy, declaration.ApprovedAt = domain.DeclarationApproved, subject, &approved
	declaration.ApprovalWhy = strings.TrimSpace(request.Why)
	// The window shortens on approval. Whoever approved read evidence that was
	// new; a quarter of an hour later it is not, and starting a failover on it
	// is starting on something nobody has looked at.
	declaration.ExpiresAt = now.Add(domain.DeclarationStartValidity)
	declaration.UpdatedAt = now
	if !s.saveDeclaration(w, r, declaration, previous) {
		return
	}
	s.recordDeclaration(r, declaration, "approved", declaration.ApprovalWhy)
	facts := s.readGroupFacts(r.Context(), group, planKindFor(declaration.Event), now)
	writeJSON(w, http.StatusOK, s.declarationBody(r, declaration, facts.evidence, now))
}

// lossAcknowledgement is why an approval does not match what the approver was
// shown, empty where it does.
//
// The figure travels back so that an approval is tied to a reading. Without it
// a console that failed to render the loss, or rendered a stale one, would
// collect an approval of a loss nobody saw -- and "I was not told how much we
// would lose" is the complaint this exists to make impossible.
func lossAcknowledgement(loss domain.ExpectedLoss, acknowledged *int) string {
	if acknowledged == nil {
		return "say what loss you are approving, in seconds, or -1 if the page told you it could not be known. " +
			"An approval that does not name the loss is not an approval of it"
	}
	switch {
	case !loss.Known || loss.WorstBehindSeconds == nil:
		if *acknowledged != -1 {
			return fmt.Sprintf("how much would be lost cannot be read from this group's evidence, and you approved "+
				"%d seconds. Read what the page says cannot be known and approve that instead, with -1", *acknowledged)
		}
		return ""
	case *acknowledged == -1:
		return fmt.Sprintf("this group's evidence does place a recovery point, at %d seconds behind, and you "+
			"approved that it could not be known. Read the figure and approve it", *loss.WorstBehindSeconds)
	case *acknowledged != *loss.WorstBehindSeconds:
		return fmt.Sprintf("you approved %d seconds of loss and this group's evidence now says %d. The evidence "+
			"moved while you were reading it: read it again and approve what it says now",
			*acknowledged, *loss.WorstBehindSeconds)
	}
	return ""
}

// withdrawalRequest is somebody taking their declaration back.
type withdrawalRequest struct {
	Why string `json:"why"`
}

func (s *Server) withdrawDeclaration(w http.ResponseWriter, r *http.Request) {
	declaration, ok := s.loadDeclaration(w, r)
	if !ok {
		return
	}
	group, found := s.store.ProtectionGroup(declaration.GroupID)
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "protection group not found")
		return
	}
	if !s.authorizeConfiguredScope(r, protectionGroupResource, declarePermission, "", group.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "protection group scope is not assigned")
		return
	}
	var request withdrawalRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
		return
	}
	if refusal := declaration.MayWithdraw(); refusal != "" {
		writeError(w, http.StatusConflict, "cannot_withdraw", refusal)
		return
	}
	now := time.Now().UTC()
	previous := declaration.UpdatedAt
	withdrawn := now
	declaration.Status, declaration.WithdrawnBy, declaration.WithdrawnAt = domain.DeclarationWithdrawn,
		s.subjectFromRequest(r), &withdrawn
	declaration.WithdrawnWhy = strings.TrimSpace(request.Why)
	declaration.UpdatedAt = now
	if !s.saveDeclaration(w, r, declaration, previous) {
		return
	}
	s.recordDeclaration(r, declaration, "withdrawn", declaration.WithdrawnWhy)
	writeJSON(w, http.StatusOK, s.declarationBody(r, declaration, declaration.Evidence, now))
}

func (s *Server) getDeclaration(w http.ResponseWriter, r *http.Request) {
	declaration, ok := s.loadDeclaration(w, r)
	if !ok {
		return
	}
	group, found := s.store.ProtectionGroup(declaration.GroupID)
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "protection group not found")
		return
	}
	if !s.authorizeConfiguredScope(r, protectionGroupResource, "read", "", group.Tags) {
		writeError(w, http.StatusForbidden, "access_denied", "protection group scope is not assigned")
		return
	}
	now := time.Now().UTC()
	facts := s.readGroupFacts(r.Context(), group, planKindFor(declaration.Event), now)
	writeJSON(w, http.StatusOK, s.declarationBody(r, declaration, facts.evidence, now))
}

func (s *Server) listDeclarations(w http.ResponseWriter, r *http.Request) {
	if s.declarations == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []declarationBody{}})
		return
	}
	now := time.Now().UTC()
	if _, err := s.declarations.ExpireDeclarations(r.Context(), now); err != nil {
		writeError(w, http.StatusInternalServerError, "store_error", "declarations could not be read")
		return
	}
	groupID := strings.TrimSpace(r.URL.Query().Get("groupId"))
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "invalid_limit", "limit is a whole number of declarations")
			return
		}
		limit = parsed
	}
	declarations, err := s.declarations.ListDeclarations(r.Context(), groupID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "store_error", "declarations could not be read")
		return
	}
	items := []declarationBody{}
	for _, declaration := range declarations {
		group, found := s.store.ProtectionGroup(declaration.GroupID)
		if found && !s.authorizeConfiguredScope(r, protectionGroupResource, "read", "", group.Tags) {
			continue
		}
		// The evidence is not read again for a list: a list is read to find
		// one, and reading the fleet once per row would make a screen somebody
		// opens at three in the morning the slowest thing in the product.
		items = append(items, s.declarationBody(r, declaration, declaration.Evidence, now))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// loadDeclaration reads one by id, after ageing out anything whose window has
// closed, so that nothing is ever approved or started against a record this
// server had not got round to expiring.
func (s *Server) loadDeclaration(w http.ResponseWriter, r *http.Request) (domain.DisasterDeclaration, bool) {
	if s.declarations == nil {
		writeError(w, http.StatusServiceUnavailable, "no_store", "this server has no database, so it keeps no declarations")
		return domain.DisasterDeclaration{}, false
	}
	if _, err := s.declarations.ExpireDeclarations(r.Context(), time.Now().UTC()); err != nil {
		writeError(w, http.StatusInternalServerError, "store_error", "the declaration could not be read")
		return domain.DisasterDeclaration{}, false
	}
	declaration, found, err := s.declarations.Declaration(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "store_error", "the declaration could not be read")
		return domain.DisasterDeclaration{}, false
	}
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "declaration not found")
		return domain.DisasterDeclaration{}, false
	}
	return declaration, true
}

// saveDeclaration writes one back, holding the caller to the version it read.
func (s *Server) saveDeclaration(w http.ResponseWriter, r *http.Request,
	declaration domain.DisasterDeclaration, expected time.Time) bool {
	err := s.declarations.SaveDeclaration(r.Context(), declaration, expected)
	switch {
	case err == nil:
		return true
	case errors.Is(err, store.ErrDeclarationChanged):
		writeError(w, http.StatusConflict, "declaration_changed",
			"somebody else approved, withdrew or started this declaration while you were reading it. Read it "+
				"again before you act on it")
	default:
		writeError(w, http.StatusInternalServerError, "store_error", "the declaration could not be stored")
	}
	return false
}

// recordDeclaration writes one line of the audit log, under the action an
// examiner looks for. Who declared, who approved, when, and in their own words
// is the first thing asked about a recovery, so it is not a line in a general
// log.
func (s *Server) recordDeclaration(r *http.Request, declaration domain.DisasterDeclaration, what, why string) {
	loss := "could not be known"
	if declaration.Loss.Known && declaration.Loss.WorstBehindSeconds != nil {
		loss = fmt.Sprintf("%d seconds behind", *declaration.Loss.WorstBehindSeconds)
	}
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(),
		Actor:  s.subjectFromRequest(r),
		Action: domain.AuditDisasterDeclaration,
		Target: "/api/v1/disaster-declarations/" + declaration.ID,
		Result: what, SourceIP: r.RemoteAddr,
		Metadata: map[string]string{
			// The drill marking is a column of its own and not something a
			// reader works out from the detail, because a drill mistaken for
			// the real thing in a year-old log is exactly the confusion an
			// examiner is looking for.
			"drill":   domain.DrillWords(declaration.Drill),
			"groupId": declaration.GroupID, "group": auditCut(declaration.GroupName, ruleValueLimit),
			"event": declaration.Event, "declaredBy": declaration.DeclaredBy,
			"approvedBy": declaration.ApprovedBy, "runId": declaration.RunID,
			"expectedLoss": loss, "evidence": declaration.Evidence.Fingerprint16(),
			"observed": auditCut(declaration.Observed, runDetailLimit),
			"why":      auditCut(why, runDetailLimit),
		},
	})
}

// planKindFor is which procedure an event asks for. A planned switch is the one
// event that is not a disaster, and it is declared through this same path so
// that the approval, the record and the fence are the same for both.
func planKindFor(event string) string {
	switch event {
	case domain.EventPlannedSwitch:
		return domain.PlanPlannedSwitch
	case domain.EventComeHome:
		return domain.PlanFailback
	}
	return domain.PlanFailover
}

// spendDeclaration marks the declaration behind a finished run as spent, so it
// stops standing in the way of the next one.
//
// A declaration is one run's authority and no more. While it reads started it
// is live, and a live declaration is held to one per group -- which is right
// while the run is going and wrong the moment it ends. Nothing used to write
// the spent status at all, so the authority never lapsed: the group that had
// just been recovered was the one group nobody could declare anything for, and
// the way home was refused by the record of the way out.
//
// It is written where the engine finds the run finished rather than where a
// step lands, because every way a run can end -- succeeded, failed, stopped --
// goes through there, and because a declaration must not be spent while a step
// of its run could still be sent.
//
// The actor is this server: no person asks for this, and recording a person
// would put a name against something nobody did.
func (s *Server) spendDeclaration(ctx context.Context, run domain.RunbookRun) {
	if s.declarations == nil || run.ID == "" {
		return
	}
	declaration, found, err := s.declarations.DeclarationForRun(ctx, run.ID)
	if err != nil || !found {
		return
	}
	// Only a started declaration is spent by its run ending. One already spent
	// is the ordinary case, because the engine comes past a finished run again
	// and again; one withdrawn or expired never reached a run of its own.
	if declaration.Status != domain.DeclarationStarted {
		return
	}
	previous := declaration.UpdatedAt
	declaration.Status, declaration.UpdatedAt = domain.DeclarationSpent, time.Now().UTC()
	if err := s.declarations.SaveDeclaration(ctx, declaration, previous); err != nil {
		// Another writer moved it, or the database refused. The run is over
		// either way; what is at stake is only whether the next declaration is
		// refused, and spendFinishedDeclarations will try again.
		slog.Warn("a finished run's declaration could not be marked spent",
			"run", run.ID, "declaration", declaration.ID, "error", err)
		return
	}
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: declaration.UpdatedAt,
		Actor:  "kloudview",
		Action: domain.AuditDisasterDeclaration,
		Target: "/api/v1/disaster-declarations/" + declaration.ID,
		Result: "spent",
		Metadata: map[string]string{
			"group": declaration.GroupID, "run": run.ID, "runStatus": run.Status,
			"why": "the run this declaration authorised has finished, so it authorises nothing further",
		},
	})
}

// spendFinishedDeclarations spends every declaration whose run is over and that
// still reads started: the save failed, or this server stopped between the run
// finishing and the save. Nothing advances a finished run again, so without
// this the group could never be declared for again, the way home included.
func (s *Server) spendFinishedDeclarations(ctx context.Context) {
	if s.declarations == nil || s.runs == nil {
		return
	}
	for _, group := range s.store.ListProtectionGroups() {
		declaration, found, err := s.declarations.LiveDeclaration(ctx, group.ID)
		if err != nil || !found || declaration.Status != domain.DeclarationStarted {
			continue
		}
		run, found, err := s.runs.Run(ctx, declaration.RunID)
		if err != nil || !found || !domain.RunFinished(run.Status) {
			continue
		}
		s.spendDeclaration(ctx, run)
	}
}
