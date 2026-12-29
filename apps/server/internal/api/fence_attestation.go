package api

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A person's word that a server is off.
//
// There are servers whose power cannot be cut from here: no controller, a
// controller that shares the failed server's power supply, a controller that
// takes the request and proves nothing. Somebody still has to decide whether
// the replacement may start. What this records is two people saying they looked
// and what they looked at, with the one thing that makes it safe written into
// every answer it gives: it is attested, and attested is not proven.
//
// Three rules keep it from quietly becoming proof. It is two different people,
// and the key the words are stored under contains who gave them, so one person
// cannot be two however the store is written or restored. It is about this run
// and this server, so last week's word does not carry. And it runs out, because
// a server somebody has confirmed is off can be switched on an hour later by
// somebody who does not know a recovery is running.

// attestationCheckedLimit bounds what one person writes about what they
// checked. Long enough for a rack, an outlet and a reading; short enough that
// it fits on the screen of somebody deciding under pressure.
const attestationCheckedLimit = 500

// fenceAttestationRequest is one person's word, as they send it.
type fenceAttestationRequest struct {
	NodeID  string `json:"nodeId"`
	State   string `json:"state"`
	Method  string `json:"method"`
	Checked string `json:"checked"`
}

// fenceAttestationBody is what this run and this server have been attested, as
// the API answers it. Words is the sentence a console puts in front of a
// person, built here rather than in the browser so the server and every export
// say the same thing.
type fenceAttestationBody struct {
	RunID  string `json:"runId"`
	NodeID string `json:"nodeId"`
	// Attested is whether two people's live words are on the record, and Proven
	// is always false. It is answered rather than left out, because a console
	// that has to infer "not proven" from a missing field is a console one
	// change away from showing this as a fence.
	Attested bool     `json:"attested"`
	Proven   bool     `json:"proven"`
	Words    string   `json:"words"`
	By       []string `json:"by"`
	Expired  []string `json:"expired,omitempty"`
	// ExpiresAt is when the pair stops counting: the earlier of the two words,
	// because a pair is only as fresh as its oldest half.
	ExpiresAt time.Time `json:"expiresAt"`
	// Attestations is every word given for this run and this server, so a later
	// screen can show what each person checked and not only that somebody did.
	// It includes words that have run out and ones somebody corrected: it is
	// the history, not the verdict.
	Attestations []domain.FenceAttestation `json:"attestations"`
	// Counted is the subset this verdict rests on -- the live, newest word from
	// each person. Anything deciding whether these words are enough reads this
	// and never Attestations, or one word that ran out an hour ago will block
	// two that are good.
	Counted []domain.FenceAttestation `json:"counted"`
	// Validity is how long one word counts for, so a console can say it
	// without a number of its own.
	ValiditySeconds int `json:"validitySeconds"`
	// Wanted is how many different people it takes.
	Wanted int `json:"wanted"`
}

func (s *Server) addFenceAttestation(w http.ResponseWriter, r *http.Request) {
	if s.runsUnavailable(w) {
		return
	}
	run, _, ok := s.loadRun(w, r)
	if !ok {
		return
	}
	// A word about a recovery that has finished could only be read as covering
	// something that already happened, so it is refused rather than kept.
	if domain.RunFinished(run.Status) {
		writeError(w, http.StatusConflict, "run_finished",
			fmt.Sprintf("this recovery is %s, so there is nothing left for a word about a server's power to bear on", run.Status))
		return
	}
	var request fenceAttestationRequest
	if err := readJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	node, ok := s.store.Resource(strings.TrimSpace(request.NodeID))
	if !ok || !runsServices(node) {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("node %s not found", request.NodeID))
		return
	}
	if !s.authorizeResourceTarget(r, powerFencingResource, powerFencingAttest, node.ID) {
		writeError(w, http.StatusForbidden, "access_denied", fmt.Sprintf("node %s scope is not assigned", node.ID))
		return
	}
	if !domain.AttestStateAllowed(request.State) {
		writeError(w, http.StatusBadRequest, "invalid_attestation",
			fmt.Sprintf("a word says the server is %q (its power is off) or %q (it can reach neither its storage nor its network), and nothing else", domain.AttestStateOff, domain.AttestStateIsolated))
		return
	}
	if !domain.AttestMethodAllowed(request.Method) {
		writeError(w, http.StatusBadRequest, "invalid_attestation",
			fmt.Sprintf("how it was checked is one of %v; a free-form answer here is what makes a record nobody can weigh later", domain.AttestMethods()))
		return
	}
	checked := strings.TrimSpace(request.Checked)
	if checked == "" {
		writeError(w, http.StatusBadRequest, "fields_required",
			"say what you checked: which outlet, which port, which reading. The whole value of this record is that somebody can weigh it afterwards")
		return
	}
	if len(checked) > attestationCheckedLimit {
		writeError(w, http.StatusBadRequest, "invalid_attestation",
			fmt.Sprintf("what was checked is longer than %d characters", attestationCheckedLimit))
		return
	}

	now := time.Now().UTC()
	attestation := domain.FenceAttestation{
		ID:     fmt.Sprintf("attest-%d", now.UnixNano()),
		RunID:  run.ID,
		NodeID: node.ID,
		State:  request.State, Method: request.Method, Checked: checked,
		By: s.subjectFromRequest(r), At: now, ExpiresAt: now.Add(domain.FenceAttestationValidity),
	}
	// The key holds who gave the word, so this replaces that person's earlier
	// one rather than adding to it: a correction is a correction, and nobody
	// becomes two people by saying it twice.
	stored := s.store.PutFenceAttestation(attestation)
	s.recordFenceAttestation(r, node, stored)
	writeJSON(w, http.StatusCreated, s.attestationBody(run.ID, node.ID))
}

func (s *Server) readFenceAttestations(w http.ResponseWriter, r *http.Request) {
	if s.runsUnavailable(w) {
		return
	}
	run, _, ok := s.loadRun(w, r)
	if !ok {
		return
	}
	nodeID := strings.TrimSpace(r.URL.Query().Get("nodeId"))
	if nodeID == "" {
		writeError(w, http.StatusBadRequest, "fields_required", "name the server these words are about, as nodeId")
		return
	}
	if !s.authorizeResourceTarget(r, powerFencingResource, powerFencingRead, nodeID) {
		writeError(w, http.StatusForbidden, "access_denied", fmt.Sprintf("node %s scope is not assigned", nodeID))
		return
	}
	writeJSON(w, http.StatusOK, s.attestationBody(run.ID, nodeID))
}

// attestationBody reads the words and says where they stand. It is one
// function because every caller -- the write, the read, the engine step and
// whatever shows a run later -- has to give the same answer in the same words.
func (s *Server) attestationBody(runID, nodeID string) fenceAttestationBody {
	items := s.store.FenceAttestations(runID, nodeID)
	verdict := domain.ReadFenceAttestations(items, runID, nodeID, time.Now().UTC())
	by := verdict.By
	if by == nil {
		by = []string{}
	}
	return fenceAttestationBody{
		RunID: runID, NodeID: nodeID,
		Attested: verdict.Attested, Proven: verdict.Proven, Words: verdict.Words,
		By: by, Expired: verdict.Expired, ExpiresAt: verdict.ExpiresAt,
		Attestations:    items,
		Counted:         verdict.Counted,
		ValiditySeconds: int(domain.FenceAttestationValidity / time.Second),
		Wanted:          domain.FenceAttestationsWanted,
	}
}

// recordFenceAttestation writes one word to the audit log. This is the part of
// a recovery that rests on a person rather than on a reading, so who said it
// and what they checked are columns of their own.
func (s *Server) recordFenceAttestation(r *http.Request, node domain.Resource, attestation domain.FenceAttestation) {
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: attestation.At, Actor: attestation.By,
		Action: domain.AuditFenceAttestation, Target: "/api/v1/runbook-runs/" + attestation.RunID + "/fence-attestations",
		Result: "attested", SourceIP: r.RemoteAddr,
		Metadata: map[string]string{
			"scope": r.Header.Get("X-KloudView-Scope"), domain.AuditRunID: attestation.RunID,
			"nodeId": node.ID, "node": auditCut(node.DisplayName(), ruleValueLimit),
			"state": attestation.State, "method": attestation.Method,
			"checked":   auditCut(attestation.Checked, ruleValueLimit),
			"expiresAt": attestation.ExpiresAt.Format(time.RFC3339),
			// Written into every record, because an audit log read three years
			// later is exactly where "attested" turns into "it was off".
			"standing": "attested by a person, never proven by this product",
		},
	})
}
