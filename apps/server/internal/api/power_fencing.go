package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// Cutting a server's power through its management controller, and saying
// honestly what that proved.
//
// The one thing a disaster day turns on is whether the failed server can still
// write. The actuator answers it on a host that answers; this answers it on one
// that does not. What makes the answer worth anything is the arithmetic in
// domain.FenceVerdict, and what makes it safe is that nothing is sent to a
// controller until the controller has been shown to belong to the server the
// record says it belongs to.

// controllerRefusal is a reason this server will not act, as against a reason
// it could not. The difference is what the operator does next: change the
// record, or go and look at the controller.
type controllerRefusal struct{ reason string }

func (c controllerRefusal) Error() string { return c.reason }

func refuse(format string, args ...any) error {
	return controllerRefusal{reason: fmt.Sprintf(format, args...)}
}

// refused reports whether this server would not act, rather than could not.
func refused(err error) bool {
	var refusal controllerRefusal
	return errors.As(err, &refusal)
}

// Bounds on one controller record. Each caps what one operator's typing costs
// every later read.
const (
	controllerSystemLimit = 64
	controllerNameLimit   = 253
)

// fenceRequestTimeout is how long one exchange with a controller may take. A
// controller is a small embedded computer and a slow one takes seconds; past
// this it is a controller that is not answering, which is an answer.
const fenceRequestTimeout = 20 * time.Second

// fenceSettleWait is the pause between the two power readings, and
// fenceTimeoutOf one exchange. Both are fields on the server so a test is not
// ten seconds of sleeping; nothing in the configuration or the API sets either.
func (s *Server) fenceSettleWait() time.Duration {
	if s.fenceSettle > 0 {
		return s.fenceSettle
	}
	return domain.FenceSettleWait
}

func (s *Server) fenceTimeoutOf() time.Duration {
	if s.fenceTimeout > 0 {
		return s.fenceTimeout
	}
	return fenceRequestTimeout
}

// ---- the record ----

// powerControllerBody is a controller as the API reads and writes it: the
// record, whether this server can act through it, and whether the files its
// references name can be read. Never a byte of what they hold.
type powerControllerBody struct {
	domain.PowerController
	// NodeName is what an operator calls the server, so a list is readable
	// without resolving every id.
	NodeName string `json:"nodeName"`
	// CutsPower is whether this server can change this controller's power at
	// all, and WhyNoPower the reason when it cannot.
	CutsPower  bool   `json:"cutsPower"`
	WhyNoPower string `json:"whyNoPower,omitempty"`
	// Credential and Authority say whether the named files resolve, so the day
	// an operator records a controller is the day a typo is found rather than
	// the day a server has to be switched off.
	Credential credentialState  `json:"credential"`
	Authority  *credentialState `json:"authority,omitempty"`
}

func (s *Server) controllerBody(controller domain.PowerController) powerControllerBody {
	body := powerControllerBody{
		PowerController: controller,
		NodeName:        s.resourceName(controller.NodeID),
		CutsPower:       controller.Kind.CutsPower(),
		WhyNoPower:      controller.Kind.WhyNoPower(),
		Credential:      s.credentials.describe(controller.CredentialRef),
	}
	if controller.Verify == domain.PowerVerifyCA {
		authority := s.credentials.describe(controller.CARef)
		body.Authority = &authority
	}
	return body
}

// splitControllerAddress reads a controller's address into a host and a port.
// A scheme, a path or a space is refused: the record names a controller, not a
// URL, and a URL in this field is how a controller record becomes a way to
// reach something else.
func splitControllerAddress(address string) (string, string, error) {
	if strings.TrimSpace(address) == "" {
		return "", "", errors.New("a controller needs an address")
	}
	// Checked before anything is trimmed: a space quietly removed here is a
	// record that does not read as what was typed.
	if strings.ContainsAny(address, " \t\r\n/\\?#@") || strings.Contains(address, "://") {
		return "", "", fmt.Errorf("%q is not a controller address: give a host or an address, with an optional port, and nothing else", address)
	}
	if len(address) > controllerNameLimit {
		return "", "", fmt.Errorf("a controller address is at most %d characters", controllerNameLimit)
	}
	host, port := address, "443"
	switch {
	case strings.Contains(address, "]:"):
		// An address in brackets with a port: [2001:db8::1]:443.
		split, number, err := net.SplitHostPort(address)
		if err != nil {
			return "", "", fmt.Errorf("%q does not name a host and a port", address)
		}
		host, port = split, number
	case strings.HasPrefix(address, "[") && strings.HasSuffix(address, "]"):
		// An address in brackets with no port. The brackets are how a URL
		// carries one and are not part of the address: keeping them made a
		// host that no dial and no certificate check could ever match, and the
		// mistake only showed up at the moment the power was wanted.
		host = strings.TrimSuffix(strings.TrimPrefix(address, "["), "]")
	case strings.Count(address, ":") == 1:
		split, number, err := net.SplitHostPort(address)
		if err != nil {
			return "", "", fmt.Errorf("%q does not name a host and a port", address)
		}
		host, port = split, number
	case strings.Count(address, ":") > 1:
		// A bare IPv6 address, which is allowed and takes the default port.
	}
	if strings.ContainsAny(host, "[]") {
		return "", "", fmt.Errorf("%q is not a controller address: write an address with a colon in it as [2001:db8::1] or [2001:db8::1]:443", address)
	}
	if host == "" {
		return "", "", fmt.Errorf("%q names a port and no host", address)
	}
	value, err := strconv.Atoi(port)
	if err != nil || value < 1 || value > 65535 {
		return "", "", fmt.Errorf("%q does not name a port between 1 and 65535", address)
	}
	return host, port, nil
}

// validatePowerController answers for a controller an operator wrote down.
// Everything that can be checked without touching the controller is checked
// here, because the day a record is written is the day a mistake in it is
// cheap.
func (s *Server) validatePowerController(controller *domain.PowerController) (string, error) {
	if !controller.Kind.Valid() {
		return "invalid_controller", fmt.Errorf("a controller's kind is one of %v", domain.PowerControllerKinds)
	}
	host, _, err := splitControllerAddress(controller.Address)
	if err != nil {
		return "invalid_controller", err
	}
	// The same rules every outward call is held to. A controller recorded on
	// this server's own loopback, on its host's link, or on a cloud metadata
	// address is refused when it is written rather than when it is used.
	if _, err := s.outbound.addressesFor(context.Background(), host); err != nil {
		return "invalid_controller", err
	}
	controller.SystemID = strings.TrimSpace(controller.SystemID)
	if len(controller.SystemID) > controllerSystemLimit || strings.ContainsAny(controller.SystemID, "/\\ \t\r\n?#") {
		return "invalid_controller", fmt.Errorf("a system id is at most %d characters and names one system of this controller", controllerSystemLimit)
	}
	switch controller.Verify {
	case domain.PowerVerifyCA:
		if !credentialRefPattern.MatchString(controller.CARef) {
			return "invalid_controller", errors.New("a controller checked against a named authority needs caRef: the name of the certificate in the credential directory")
		}
		controller.Pin = ""
		controller.ServerName = strings.TrimSpace(controller.ServerName)
		if len(controller.ServerName) > controllerNameLimit || strings.ContainsAny(controller.ServerName, " \t\r\n/\\:") {
			return "invalid_controller", errors.New("serverName is the name on the controller's certificate, where that is not its address")
		}
	case domain.PowerVerifyPin:
		if _, err := pinDigest(controller.Pin); err != nil {
			return "invalid_controller", err
		}
		controller.Pin = strings.ToLower(strings.TrimSpace(controller.Pin))
		controller.CARef, controller.ServerName = "", ""
	default:
		return "invalid_controller", fmt.Errorf(
			"a controller's certificate is checked against a named authority (%q) or one pinned certificate (%q). There is no way to record one that is not checked",
			domain.PowerVerifyCA, domain.PowerVerifyPin)
	}
	if !credentialRefPattern.MatchString(controller.CredentialRef) {
		return "invalid_controller", errors.New("credentialRef names the controller's login in the credential directory on this server's host; it is a name, never the login itself")
	}
	controller.Note = strings.TrimSpace(controller.Note)
	if len(controller.Note) > protectionNoteLimit {
		return "invalid_controller", fmt.Errorf("a note is longer than %d characters", protectionNoteLimit)
	}
	return "", nil
}

// ---- carrying out one power action ----

// nodeIdentity is what the server itself last said about its network
// interfaces, which is the one fact about it that its controller can also see.
func (s *Server) nodeIdentity(resource domain.Resource) domain.NodeIdentity {
	identity := domain.NodeIdentity{}
	inventory, ok := s.store.Inventory(resource.AgentID)
	if !ok {
		return identity
	}
	identity.ReportedAt = inventory.ObservedAt
	values, ok := inventory.Data["interfaces"].([]any)
	if !ok {
		return identity
	}
	for _, value := range values {
		item, ok := value.(map[string]any)
		if !ok {
			continue
		}
		if mac, ok := item["mac"].(string); ok && mac != "" {
			identity.MACAddresses = append(identity.MACAddresses, mac)
		}
	}
	return identity
}

// alsoReports names another server that reported this address. Cloned machines
// and a card moved between two chassis both leave one address on two servers.
func (s *Server) alsoReports(resource domain.Resource, mac string) (string, bool) {
	for _, other := range s.store.ListResources() {
		if other.ID == resource.ID || other.AgentID == "" || other.AgentID == resource.AgentID || !runsServices(other) {
			continue
		}
		if s.nodeIdentity(other).ReportsMAC(mac) {
			return other.DisplayName(), true
		}
	}
	return "", false
}

// powerAttempt carries out one of the three things a controller may be asked,
// and stores what it proved before answering with it. asked carries the action,
// who asked and why, and the run and step it belongs to where there is one.
func (s *Server) powerAttempt(ctx context.Context, resource domain.Resource, controller domain.PowerController, asked domain.FenceAttempt) domain.FenceAttempt {
	return s.recordOutcome(ctx, s.askController(ctx, resource, controller, newFenceAttempt(resource, asked)))
}

// newFenceAttempt fills in what every attempt starts with.
func newFenceAttempt(resource domain.Resource, asked domain.FenceAttempt) domain.FenceAttempt {
	now := time.Now().UTC()
	asked.ID, asked.NodeID, asked.StartedAt = fmt.Sprintf("fence-%d", now.UnixNano()), resource.ID, now
	asked.Reads, asked.Proven, asked.Unproven = []domain.PowerRead{}, []string{}, []string{}
	return asked
}

// refusedAttempt is an attempt that ends here with nothing sent, and why.
func refusedAttempt(attempt domain.FenceAttempt, reason string) domain.FenceAttempt {
	attempt.Outcome = domain.FenceRefused
	attempt.Unproven = append(attempt.Unproven, reason)
	attempt.FinishedAt = time.Now().UTC()
	return attempt
}

// askController is the exchange itself.
//
// The order is the order it has to be: build the client, find the system,
// prove the controller is this server's, and only then change anything. A
// controller that is not proven is never sent a thing.
func (s *Server) askController(ctx context.Context, resource domain.Resource, controller domain.PowerController, attempt domain.FenceAttempt) domain.FenceAttempt {
	stop := func(err error) domain.FenceAttempt {
		if refused(err) {
			return refusedAttempt(attempt, err.Error())
		}
		attempt.Outcome = domain.FenceUnknown
		attempt.Unproven = append(attempt.Unproven, err.Error())
		attempt.FinishedAt = time.Now().UTC()
		return attempt
	}

	timeout := s.fenceTimeoutOf()
	client, err := s.redfishClientFor(controller, timeout)
	if err != nil {
		// Everything that fails here fails because of what is written down: the
		// kind, the address, the way the certificate is checked, the
		// credential. Nothing has been sent.
		return stop(controllerRefusal{reason: err.Error()})
	}

	exchange, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	system, err := client.system(exchange, controller.SystemID)
	if err != nil {
		return stop(err)
	}
	identity := client.identity(exchange, system)
	attempt.Identity = domain.CheckPowerControllerIdentity(identity, s.nodeIdentity(resource), resource.DisplayName())
	if other, shared := s.alsoReports(resource, attempt.Identity.Matched); attempt.Identity.Proven && shared {
		attempt.Identity = attempt.Identity.SharedWith(other)
	}
	if !attempt.Identity.Proven {
		return refusedAttempt(attempt,
			"the controller was not proven to belong to this server, so nothing was sent to it: "+attempt.Identity.Evidence)
	}
	attempt.Reads = append(attempt.Reads, domain.PowerRead{At: time.Now().UTC(), State: system.PowerState})

	if attempt.Action == domain.PowerActionRead {
		return s.settleRead(attempt, system.PowerState)
	}
	// The last thing before the power changes, so an attempt that was refused
	// or never reached the controller is not recorded as one that went out.
	if err := s.recordSending(ctx, &attempt); err != nil {
		return stop(err)
	}
	// The write may have waited on a slow database, and the request that
	// follows it has to have its own time.
	exchange, cancel = context.WithTimeout(ctx, timeout)
	defer cancel()
	switch attempt.Action {
	case domain.PowerActionOn:
		return s.settleOn(ctx, exchange, client, controller, attempt, system)
	default:
		return s.settleOff(ctx, exchange, client, controller, attempt, resource, system)
	}
}

// settleRead is a check: one reading, changing nothing. One reading is not a
// fence and the record says so, because a screen that showed "Off" after a
// check would be read as one.
func (s *Server) settleRead(attempt domain.FenceAttempt, state string) domain.FenceAttempt {
	attempt.FinishedAt = time.Now().UTC()
	attempt.Proven = append(attempt.Proven, "the controller belongs to this server: "+attempt.Identity.Evidence)
	switch state {
	case domain.PowerOn:
		attempt.Outcome = domain.FencePoweredOn
		attempt.Proven = append(attempt.Proven, "the controller reports the server is on")
	case domain.PowerOff:
		attempt.Outcome = domain.FenceUnknown
		attempt.Unproven = append(attempt.Unproven,
			"the controller reports the power is off. One reading is not a fence: nothing here asked for the power to be cut, nothing read the state a second time, and nothing checked that the server has stopped reporting")
	default:
		attempt.Outcome = domain.FenceUnknown
		attempt.Unproven = append(attempt.Unproven, fmt.Sprintf("the controller reports the power state as %q, which is neither on nor off", state))
	}
	return attempt
}

// settleOn switches a server back on, which is a failback and a decision of its
// own. It is never part of a fence and a fence never ends here.
func (s *Server) settleOn(ctx, exchange context.Context, client *redfishClient, controller domain.PowerController, attempt domain.FenceAttempt, system redfishSystem) domain.FenceAttempt {
	attempt.Proven = append(attempt.Proven, "the controller belongs to this server: "+attempt.Identity.Evidence)
	if err := client.reset(exchange, system, domain.PowerActionOn); err != nil {
		attempt.Outcome = domain.FenceUnknown
		attempt.Unproven = append(attempt.Unproven, "the controller did not take the request to switch the server on: "+err.Error())
		attempt.FinishedAt = time.Now().UTC()
		return attempt
	}
	attempt.Proven = append(attempt.Proven, "the controller took the request to switch the server on")
	time.Sleep(s.fenceSettleWait())
	// A deadline of its own, for the same reason the fence's second reading has
	// one: the first exchange may have spent most of its time waiting on a slow
	// controller, and a reading taken through a context that has already run
	// out would report "it did not answer" about this server's clock. A server
	// that did start, reported as unknown, is a failback somebody repeats.
	second, cancel := context.WithTimeout(ctx, s.fenceTimeoutOf())
	defer cancel()
	state, err := client.powerState(second, controller.SystemID)
	attempt.Reads = append(attempt.Reads, domain.PowerRead{At: time.Now().UTC(), State: state, Error: errorWords(err)})
	attempt.FinishedAt = time.Now().UTC()
	switch {
	case state == domain.PowerOn:
		attempt.Outcome = domain.FencePoweredOn
		attempt.Proven = append(attempt.Proven, "the controller reports the server is on")
	case err != nil:
		attempt.Outcome = domain.FenceUnknown
		attempt.Unproven = append(attempt.Unproven, "the power state could not be read after the request: "+err.Error())
	default:
		attempt.Outcome = domain.FenceUnknown
		attempt.Unproven = append(attempt.Unproven, fmt.Sprintf("the controller reports the power state as %q after being asked to switch the server on", state))
	}
	return attempt
}

// settleOff is the fence. It reads the state, cuts the power, reads twice more,
// and hands the whole of it to domain.FenceVerdict.
//
// The cut goes out whatever the first reading said, including when it said the
// power was already off.
//
// It did not, and that was the hole. A controller reporting off before anything
// was sent took this path: no request, OffAccepted recorded true anyway, and
// the reading taken BEFORE the request counted as the first of the two after
// it. All four legs of a proof read as satisfied while two were degenerate --
// a request never made, and a reading from before it -- leaving one controller
// claim sampled twice. Measured in a lab against a controller reporting off
// about a machine that was on throughout: the run called the fence proven,
// promoted the standby, and sent nothing at all to the old primary. Nothing in
// the stored observation afterwards could tell that case from a fence.
//
// The reasoning it came from is sound and is about a different case. A
// power-off whose acknowledgement was lost IS settled by reading the state,
// because something was done and only the answer is missing. A controller that
// says "already off" is the opposite: nothing was done, and the only evidence
// for not doing it is the claim being tested. The first has an action behind
// it; the second has the claim alone.
//
// So the cut is sent. On a machine that is genuinely off it changes nothing --
// which is exactly why sending it costs nothing -- and on a machine the
// controller is lying about it does the one thing a fence is for. Where the
// controller refuses it, OffAccepted stays false and no proof follows, which is
// what this product already does with a refused request.
func (s *Server) settleOff(ctx, exchange context.Context, client *redfishClient, controller domain.PowerController, attempt domain.FenceAttempt, resource domain.Resource, system redfishSystem) domain.FenceAttempt {
	observation := domain.FenceObservation{
		Identity: attempt.Identity, SentAt: time.Now().UTC(), SilenceWanted: domain.FenceSilenceWanted,
	}
	// Recorded, never counted. What the controller said before the cut is
	// worth having in the record -- it is the difference between a host that
	// had already gone and one this run took down -- and it is not evidence
	// that the cut worked.
	observation.AlreadyOff = system.PowerState == domain.PowerOff
	// The reading taken before the request is not one of the two taken after
	// it. Both of those are read below.
	attempt.Reads = nil
	if err := client.reset(exchange, system, domain.PowerActionOff); err != nil {
		observation.OffError = err.Error()
	} else {
		observation.OffAccepted = true
	}
	state, err := client.powerState(exchange, controller.SystemID)
	observation.Reads = append(observation.Reads, domain.PowerRead{At: time.Now().UTC(), State: state, Error: errorWords(err)})

	// The settle wait, then the second reading. A fresh deadline, because the
	// first exchange may already have spent the whole of its own waiting for a
	// controller that was not answering, and a second reading taken through a
	// dead context would record "the controller stopped answering" about this
	// server's clock rather than about the controller.
	time.Sleep(s.fenceSettleWait())
	second, cancel := context.WithTimeout(ctx, s.fenceTimeoutOf())
	defer cancel()
	state, err = client.powerState(second, controller.SystemID)
	observation.Reads = append(observation.Reads, domain.PowerRead{At: time.Now().UTC(), State: state, Error: errorWords(err)})

	if agent, ok := s.store.Agent(resource.AgentID); ok && !agent.LastSeenAt.IsZero() {
		observation.AgentEverSeen = true
		observation.AgentLastSeen = agent.LastSeenAt.UTC()
	}
	observation.Now = time.Now().UTC()

	verdict := domain.FenceVerdict(observation)
	attempt.Reads = observation.Reads
	attempt.Outcome = verdict.Outcome
	attempt.Proven = verdict.Proven
	attempt.Unproven = verdict.Unproven
	attempt.FinishedAt = observation.Now
	return attempt
}

func errorWords(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// ---- the routes ----

// Four grants, because they are four different trusts. Reading what is
// recorded and what a controller says is one. Cutting a server's power is the
// second and is the one that cannot be taken back. Switching a server on again
// is the third, because a failback is a decision somebody makes on purpose and
// not the other half of a fence. Changing what a controller is -- its address,
// its credential, the way its certificate is checked -- is the fourth, and it
// is the same grant that guards who may declare a disaster, because somebody
// who can repoint a controller can decide which server gets switched off.
const (
	powerFencingResource = "power-fencing"
	powerFencingRead     = "read"
	powerFencingFence    = "fence"
	powerFencingPowerOn  = "power-on"
	powerFencingAttest   = "attest"
)

func (s *Server) listPowerControllers(w http.ResponseWriter, r *http.Request) {
	visible := s.resourceAuthorizer(r, powerFencingResource, powerFencingRead)
	items := []powerControllerBody{}
	for _, controller := range s.store.ListPowerControllers() {
		if visible(controller.NodeID) {
			items = append(items, s.controllerBody(controller))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// controllerFor is the node and its controller, or the refusal an operator
// reads. A node with no controller is a 404 that says to record one, because
// trying again is not the answer.
func (s *Server) controllerFor(w http.ResponseWriter, r *http.Request, action string) (domain.Resource, domain.PowerController, bool) {
	nodeID := r.PathValue("nodeId")
	resource, ok := s.store.Resource(nodeID)
	if !ok || !runsServices(resource) {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("node %s not found", nodeID))
		return resource, domain.PowerController{}, false
	}
	if !s.authorizeResourceTarget(r, powerFencingResource, action, nodeID) {
		writeError(w, http.StatusForbidden, "access_denied", fmt.Sprintf("node %s scope is not assigned", nodeID))
		return resource, domain.PowerController{}, false
	}
	controller, ok := s.store.PowerController(nodeID)
	if !ok {
		writeError(w, http.StatusNotFound, "no_power_controller",
			fmt.Sprintf("%s has no management controller recorded, so this server cannot read or change its power. Record one before a recovery needs it", resource.DisplayName()))
		return resource, controller, false
	}
	return resource, controller, true
}

func (s *Server) getPowerController(w http.ResponseWriter, r *http.Request) {
	_, controller, ok := s.controllerFor(w, r, powerFencingRead)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.controllerBody(controller))
}

func (s *Server) putPowerController(w http.ResponseWriter, r *http.Request) {
	nodeID := r.PathValue("nodeId")
	resource, ok := s.store.Resource(nodeID)
	if !ok || !runsServices(resource) {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("node %s not found", nodeID))
		return
	}
	if !s.authorizeResourceTarget(r, protectionGroupResource, domain.DeclareAuthority, nodeID) {
		writeError(w, http.StatusForbidden, "access_denied", fmt.Sprintf("node %s scope is not assigned", nodeID))
		return
	}
	var controller domain.PowerController
	if err := readJSON(r, &controller); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	controller.NodeID = nodeID
	if code, err := s.validatePowerController(&controller); err != nil {
		writeError(w, http.StatusBadRequest, code, err.Error())
		return
	}
	previous, existed := s.store.PowerController(nodeID)
	controller.UpdatedBy = s.subjectFromRequest(r)
	stored := s.store.PutPowerController(controller)
	s.recordAuthorityChange(r, "power-controller", nodeID, controllerAuditFields(&previous, existed), controllerAuditFields(&stored, true))
	status := http.StatusCreated
	if existed {
		status = http.StatusOK
	}
	writeJSON(w, status, s.controllerBody(stored))
}

func (s *Server) deletePowerController(w http.ResponseWriter, r *http.Request) {
	nodeID := r.PathValue("nodeId")
	controller, ok := s.store.PowerController(nodeID)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "no management controller is recorded for this node")
		return
	}
	if !s.authorizeResourceTarget(r, protectionGroupResource, domain.DeclareAuthority, nodeID) {
		writeError(w, http.StatusForbidden, "access_denied", fmt.Sprintf("node %s scope is not assigned", nodeID))
		return
	}
	if err := s.store.DeletePowerController(nodeID); err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "no management controller is recorded for this node")
		return
	}
	s.recordAuthorityChange(r, "power-controller", nodeID, controllerAuditFields(&controller, true), map[string]json.RawMessage{})
	w.WriteHeader(http.StatusNoContent)
}

// controllerAuditFields is a controller as the audit log keeps it, field by
// field. The references are kept because changing which credential a controller
// uses is exactly the change worth seeing; what the references point at is not
// read here at all.
func controllerAuditFields(controller *domain.PowerController, exists bool) map[string]json.RawMessage {
	fields := map[string]json.RawMessage{}
	if controller == nil || !exists {
		return fields
	}
	_ = json.Unmarshal([]byte(plainJSON(controller)), &fields)
	for _, name := range []string{"nodeId", "updatedAt", "updatedBy"} {
		delete(fields, name)
	}
	return fields
}

// powerRequest is what a caller says when they ask for a power action: why.
type powerRequest struct {
	Reason string `json:"reason"`
	// RunID binds an attempt to a procedure where one asked for it.
	RunID string `json:"runId,omitempty"`
}

func (s *Server) checkPowerController(w http.ResponseWriter, r *http.Request) {
	s.powerAction(w, r, domain.PowerActionRead, powerFencingRead)
}

func (s *Server) fencePowerController(w http.ResponseWriter, r *http.Request) {
	s.powerAction(w, r, domain.PowerActionOff, powerFencingFence)
}

func (s *Server) powerOnController(w http.ResponseWriter, r *http.Request) {
	s.powerAction(w, r, domain.PowerActionOn, powerFencingPowerOn)
}

// powerAction is the one path every power action takes: find the node and its
// controller, carry the action out, record it, audit it, answer with the whole
// of what was proven and what was not.
func (s *Server) powerAction(w http.ResponseWriter, r *http.Request, action, grant string) {
	resource, controller, ok := s.controllerFor(w, r, grant)
	if !ok {
		return
	}
	var request powerRequest
	if r.ContentLength > 0 {
		if err := readJSON(r, &request); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	if len(request.Reason) > protectionNoteLimit {
		writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("a reason is longer than %d characters", protectionNoteLimit))
		return
	}
	// Cutting a server's power is not something anybody does by accident, so it
	// says why. A reading changes nothing and needs none.
	if action != domain.PowerActionRead && strings.TrimSpace(request.Reason) == "" {
		writeError(w, http.StatusBadRequest, "fields_required", "say why this server's power is being changed; it goes on the record")
		return
	}
	asked := domain.FenceAttempt{Action: action, RunID: strings.TrimSpace(request.RunID),
		RequestedBy: s.subjectFromRequest(r), Reason: strings.TrimSpace(request.Reason)}
	var attempt domain.FenceAttempt
	if refusal := s.powerCutRefused(r.Context(), resource.ID, action); refusal != "" {
		attempt = s.recordOutcome(r.Context(), refusedAttempt(newFenceAttempt(resource, asked), refusal))
	} else {
		// Kept, readings included. One reading is held per node, so readings
		// cannot bury the attempts that matter, and the held one is what says
		// the controller is proven.
		attempt = s.powerAttempt(r.Context(), resource, controller, asked)
	}
	s.recordFenceAttempt(s.subjectFromRequest(r), r.Header.Get("X-KloudView-Scope"), r.RemoteAddr, resource, attempt)
	status := http.StatusOK
	if attempt.Outcome == domain.FenceRefused {
		status = http.StatusConflict
	}
	writeJSON(w, status, attempt)
}

func (s *Server) listFenceAttempts(w http.ResponseWriter, r *http.Request) {
	nodeID := r.PathValue("nodeId")
	if !s.authorizeResourceTarget(r, powerFencingResource, powerFencingRead, nodeID) {
		writeError(w, http.StatusForbidden, "access_denied", fmt.Sprintf("node %s scope is not assigned", nodeID))
		return
	}
	items, err := s.fenceAttempts.FenceAttempts(r.Context(), nodeID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "attempts_unreadable", "what was asked of this server's power could not be read")
		return
	}
	if items == nil {
		items = []domain.FenceAttempt{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// recordFenceAttempt writes one attempt to the audit log. A bank is examined on
// who cut which server's power, when, why, and what was taken as proof, so all
// five are columns rather than a sentence.
//
// It takes who and from where rather than a request, because the fence that
// matters most is the one a procedure carries out in the middle of a recovery,
// and there is no request behind that one. A fence missing from the audit log
// is the fence nobody can account for afterwards.
func (s *Server) recordFenceAttempt(actor, scope, source string, resource domain.Resource, attempt domain.FenceAttempt) {
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(), Actor: actor,
		Action: domain.AuditPowerFencing, Target: "/api/v1/power-controllers/" + resource.ID, Result: auditResult(attempt.Outcome),
		SourceIP: source,
		Metadata: map[string]string{
			"scope": scope, "nodeId": resource.ID,
			"node": auditCut(resource.DisplayName(), ruleValueLimit), "powerAction": attempt.Action,
			"outcome": attempt.Outcome, "runId": attempt.RunID,
			"reason":   auditCut(attempt.Reason, ruleValueLimit),
			"identity": auditCut(attempt.Identity.Evidence, ruleValueLimit),
			"proven":   auditCut(strings.Join(attempt.Proven, "; "), runDetailLimit),
			"unproven": auditCut(strings.Join(attempt.Unproven, "; "), runDetailLimit),
		},
	})
}

// auditResult is the one word the audit log's own column takes.
func auditResult(outcome string) string {
	switch outcome {
	case domain.FenceProven, domain.FencePoweredOn:
		return "succeeded"
	case domain.FenceRefused:
		return "refused"
	default:
		return "unknown"
	}
}
