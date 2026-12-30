package domain

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// A disaster day turns on one question: can this server still write? The
// host-side actuator answers it by stopping the service, and a host that does
// not answer cannot be asked. What is left is the management controller beside
// the server, which can cut its power whatever the operating system is doing.
//
// Everything in this file is the arithmetic of that: what a controller may be
// asked, what ties a controller to the server it claims to sit beside, and --
// the only part that really matters -- what it takes to say the word "fenced".
// Nothing here reads the network. The server-side half is in the api package;
// this is the half a test can walk every case of.

// ---- the controller record ----

// PowerControllerKind is the protocol a controller speaks.
type PowerControllerKind string

const (
	// ControllerRedfish is the one this server acts through. It is HTTPS, so
	// the certificate can be checked against a named authority or a pinned
	// certificate and the connection can be pinned to an address that passed
	// the address rules.
	ControllerRedfish PowerControllerKind = "redfish"
	// ControllerIPMI is recorded and never acted on. See WhyNoPower.
	ControllerIPMI PowerControllerKind = "ipmi"
)

// PowerControllerKinds are the kinds a controller may be recorded as, in the
// order the console offers them.
var PowerControllerKinds = []PowerControllerKind{ControllerRedfish, ControllerIPMI}

// Valid reports whether the kind is one this server stores.
func (k PowerControllerKind) Valid() bool { return slices.Contains(PowerControllerKinds, k) }

// CutsPower reports whether this server can act through this kind at all.
func (k PowerControllerKind) CutsPower() bool { return k == ControllerRedfish }

// WhyNoPower is why a kind cannot be acted through, in the words the refusal
// and the console both use. Empty for a kind that can.
//
// IPMI is recorded because an operator with an IPMI-only controller has a real
// gap and writing it down is how the gap reaches a screen; the alternative is a
// node that looks as though nobody thought about it. What it would take is
// named rather than implied, so the decision is in front of whoever reads it.
func (k PowerControllerKind) WhyNoPower() string {
	if k.CutsPower() {
		return ""
	}
	return "this server does not cut power over IPMI. Reaching an IPMI controller means running ipmitool, " +
		"which takes its password either on a command line that every account on this host can read in /proc " +
		"or in its environment, and nothing in this product has been proven against a real IPMI controller. " +
		"Record the server's Redfish controller instead, or cut its power by hand and record two people's word for it"
}

// How a controller's certificate is checked. There is no third way and nothing
// that turns the check off.
const (
	// PowerVerifyCA checks the certificate against a named authority, and the
	// name against the certificate.
	PowerVerifyCA = "ca"
	// PowerVerifyPin accepts one certificate and no other. A controller's
	// certificate is usually self-signed and carries a name nobody reaches it
	// by, which is what a pin is for.
	PowerVerifyPin = "pin"
)

// PowerVerifyModes are the ways a certificate may be checked.
var PowerVerifyModes = []string{PowerVerifyCA, PowerVerifyPin}

// PowerController is the management controller beside one server, as an
// operator records it. It never holds a secret: CredentialRef and CARef name
// files in the credential directory on the KloudView server's own host.
type PowerController struct {
	NodeID string              `json:"nodeId"`
	Kind   PowerControllerKind `json:"kind"`
	// Address is the controller's own address, with an optional port. It is
	// never the server's: a controller that answers on the server's address is
	// the server, and cutting its power through itself is not fencing.
	Address string `json:"address"`
	// SystemID is which system of the controller's to act on. Empty is right
	// for a controller that has exactly one, which is every rack server; a
	// controller with more than one is refused rather than guessed at.
	SystemID string `json:"systemId,omitempty"`
	// Verify is PowerVerifyCA or PowerVerifyPin.
	Verify string `json:"verify"`
	// CARef names the authority in the credential directory, for PowerVerifyCA.
	CARef string `json:"caRef,omitempty"`
	// Pin is "sha256:" and the hex digest of the one certificate accepted, for
	// PowerVerifyPin.
	Pin string `json:"pin,omitempty"`
	// ServerName is the name the certificate is checked against where it is not
	// the address, for PowerVerifyCA.
	ServerName string `json:"serverName,omitempty"`
	// CredentialRef names the controller's login in the credential directory.
	CredentialRef string    `json:"credentialRef"`
	Note          string    `json:"note,omitempty"`
	UpdatedBy     string    `json:"updatedBy,omitempty"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// ---- what a controller may be asked ----

// The closed list. Read the power state, switch off hard, switch on. A
// procedure cannot ask a controller to restart a server, reset itself, mount
// media or anything else, because nothing names those.
//
// Switching on is here for a failback and is a decision of its own: it is never
// part of fencing, and a fence never leaves a server on.
const (
	PowerActionRead = "power.read"
	PowerActionOff  = "power.off"
	PowerActionOn   = "power.on"
)

// powerActions is the list, in the order a reader meets them.
var powerActions = []string{PowerActionOff, PowerActionOn, PowerActionRead}

// PowerActions lists what a controller may be asked, in a fixed order.
func PowerActions() []string { return slices.Clone(powerActions) }

// PowerActionAllowed reports whether an action is one a controller may be
// asked for.
func PowerActionAllowed(action string) bool { return slices.Contains(powerActions, action) }

// Power states, written as a controller writes them. Only Off is off: a server
// reported PoweringOff is a server that is still running.
const (
	PowerOff = "Off"
	PowerOn  = "On"
)

// ---- tying a controller to its server ----

// ControllerIdentity is what a controller says about the system it sits beside.
//
// MACAddresses are the system's own network interfaces as the controller's
// inventory holds them, which is the one fact about the server that both the
// controller and the server itself can see. A system UUID and a serial are
// recorded beside it, for a person to check against an asset register, but they
// are not the proof: the agent runs unprivileged and /sys/class/dmi/id holds
// the UUID and the serial at mode 0400 root, so this product has never had
// either from the server's side.
type ControllerIdentity struct {
	MACAddresses []string
	UUID         string
	Serial       string
	Model        string
}

// NodeIdentity is what the server itself last reported about its interfaces.
type NodeIdentity struct {
	MACAddresses []string
	ReportedAt   time.Time
}

// IdentityCheck is whether a controller is this server's, and what says so.
type IdentityCheck struct {
	Proven bool `json:"proven"`
	// Evidence is the whole of what the record and the screen show. It names
	// what matched, or what the controller reports that the server does not.
	Evidence string `json:"evidence"`
	// Matched is the interface that tied them, normalised.
	Matched string `json:"matched,omitempty"`
}

// CheckPowerControllerIdentity decides whether a controller belongs to the
// server a record says it belongs to, before anything is sent to it.
//
// The failure it exists for is the ordinary one: a controller record copied
// from the row above and never corrected, so the product cuts the power to a
// server that was working. A match on one interface both sides report is
// enough; nothing to compare on either side is a refusal, not a pass.
func CheckPowerControllerIdentity(controller ControllerIdentity, node NodeIdentity, nodeName string) IdentityCheck {
	says := controllerSays(controller)
	fromController := usableMACs(controller.MACAddresses)
	fromNode := usableMACs(node.MACAddresses)
	if len(fromController) == 0 {
		return IdentityCheck{Evidence: fmt.Sprintf(
			"the controller reports no network interface for this system, so nothing ties it to %s%s", nodeName, says)}
	}
	if len(fromNode) == 0 {
		return IdentityCheck{Evidence: fmt.Sprintf(
			"%s has reported no network interface, so nothing ties the controller to it; it has to send one inventory before its power can be cut%s", nodeName, says)}
	}
	for _, mac := range fromController {
		if slices.Contains(fromNode, mac) {
			return IdentityCheck{Proven: true, Matched: mac, Evidence: fmt.Sprintf(
				"the controller reports %s, which %s has also reported%s", writeMAC(mac), nodeName, says)}
		}
	}
	return IdentityCheck{Evidence: fmt.Sprintf(
		"the controller reports %s, and %s has reported none of them, so this controller may belong to another server%s",
		writeMACs(fromController), nodeName, says)}
}

// ReportsMAC is whether a node reported this address, written any way.
func (n NodeIdentity) ReportsMAC(mac string) bool {
	return slices.Contains(usableMACs(n.MACAddresses), normaliseMAC(mac))
}

// SharedWith takes the proof away. An address two servers report says which
// pair the controller belongs to and not which one, and cutting the power of
// the wrong one is the outage this check exists to prevent.
func (c IdentityCheck) SharedWith(other string) IdentityCheck {
	return IdentityCheck{Evidence: fmt.Sprintf(
		"the only thing tying the controller to this server is %s, and %s reports the same address, so the controller may be either one's", writeMAC(c.Matched), other)}
}

// controllerSays is what the controller claims about itself, recorded beside
// the proof for a person to check against an asset register. It is never part
// of the decision: nothing on the server's side has ever carried either value.
func controllerSays(controller ControllerIdentity) string {
	parts := []string{}
	if controller.Serial != "" {
		parts = append(parts, "serial "+controller.Serial)
	}
	if controller.UUID != "" {
		parts = append(parts, "system UUID "+controller.UUID)
	}
	if controller.Model != "" {
		parts = append(parts, "model "+controller.Model)
	}
	if len(parts) == 0 {
		return ""
	}
	return ". The controller says it is " + strings.Join(parts, ", ")
}

// usableMACs is the interfaces worth comparing: lowercase, separators removed,
// in the order they were reported, without repeats. An all-zero address is
// what a controller reports for a slot with no card in it, and the server's
// loopback has none at all; neither identifies anything.
func usableMACs(reported []string) []string {
	usable := make([]string, 0, len(reported))
	for _, raw := range reported {
		mac := normaliseMAC(raw)
		if mac == "" || mac == "000000000000" || slices.Contains(usable, mac) {
			continue
		}
		usable = append(usable, mac)
	}
	return usable
}

func normaliseMAC(raw string) string {
	mac := strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f':
			return r
		case r >= 'A' && r <= 'F':
			return r + ('a' - 'A')
		default:
			return -1
		}
	}, strings.TrimSpace(raw))
	if len(mac) != 12 {
		return ""
	}
	return mac
}

// writeMAC puts an interface back the way an operator reads it.
func writeMAC(mac string) string {
	parts := make([]string, 0, 6)
	for i := 0; i+2 <= len(mac); i += 2 {
		parts = append(parts, mac[i:i+2])
	}
	return strings.Join(parts, ":")
}

func writeMACs(macs []string) string {
	written := make([]string, 0, len(macs))
	for _, mac := range macs {
		written = append(written, writeMAC(mac))
	}
	return strings.Join(written, ", ")
}

// ---- what it takes to say fenced ----

// Fence outcomes. There are four and the difference between them is the whole
// value of this item.
const (
	// FenceProven is the only one that lets a replacement start: this server
	// cannot write, and here is what says so.
	FenceProven = "fenced"
	// FenceUnknown is everything that is not proof. A request the controller
	// accepted, a controller that went quiet, a controller and a node that
	// disagree. A person decides what happens next.
	FenceUnknown = "unknown"
	// FenceRefused is a fence that was never sent, because the controller was
	// not proven to belong to the server.
	FenceRefused = "refused"
	// FencePoweredOn is a power state read as on, which is what a failback
	// wants and what a fence must never end on.
	FencePoweredOn = "powered_on"
)

// FenceSettleWait is how long this server waits between the two power-state
// readings. A server told to cut power hard reports Off within a second or two
// and a controller's own inventory lags a little behind the hardware, so this
// is the pause that makes the second reading a second reading rather than an
// echo of the first.
const FenceSettleWait = 10 * time.Second

// FenceSilenceWanted is how long the server must have said nothing. It is what
// the rest of this product already means by a node being offline, so the fence
// and the fleet view never disagree about whether a node is quiet.
const FenceSilenceWanted = DefaultAgentMaxAge

// PowerRead is one reading of the power state. State is empty where the
// controller did not answer, and Error says why.
type PowerRead struct {
	At    time.Time `json:"at"`
	State string    `json:"state,omitempty"`
	Error string    `json:"error,omitempty"`
}

// FenceObservation is everything one fence attempt observed. It is filled in by
// the api package and read here, so every case of the verdict is testable
// without a controller.
type FenceObservation struct {
	// Identity is what tied the controller to the server, checked before
	// anything was sent.
	Identity IdentityCheck
	// OffAccepted is whether the controller took the request at all, and
	// OffError what it said when it did not.
	OffAccepted bool
	OffError    string
	// AlreadyOff is a controller that reported the power off before the cut was
	// sent. It is recorded and it proves nothing.
	//
	// It used to mean "so nothing was sent", and to count as a proof. The claim
	// being tested was the reason for not testing it: a controller reporting
	// off about a machine that was running produced a proven fence with no
	// request sent, measured in a lab. The cut now goes out whatever this says,
	// so this is the difference between a host that had already gone and one
	// this run took down -- which is worth recording and is not evidence.
	AlreadyOff bool
	// Reads are the power states read after the request, in the order they
	// were taken. A fence takes two: one at once and one after FenceSettleWait.
	Reads []PowerRead
	// AgentLastSeen is when the server itself last reported, and AgentEverSeen
	// whether it ever has.
	AgentLastSeen time.Time
	AgentEverSeen bool
	// SentAt is when the request went out, and Now is this server's clock.
	SentAt time.Time
	Now    time.Time
	// SilenceWanted is how long the server must have been quiet for.
	SilenceWanted time.Duration
}

// NothingReadTheServer is what every fence rests on and none of them covers. It
// is said beside every fence that counts, because a controller has been measured
// to ignore a cut and report the power off about a server that went on writing.
// It changes nothing about what a fence allows.
const NothingReadTheServer = "nothing read the server itself: that its power is off is its management controller's word, " +
	"and a server that is running and cut off from the network is just as silent"

// FenceVerdict is what a fence attempt proved, and what it did not.
type FenceVerdictResult struct {
	Outcome string `json:"outcome"`
	// Proven and Unproven are both plain sentences, because what this answers
	// is a person's question at three in the morning. A screen that showed only
	// the outcome would be a screen that has to be trusted; these are what it
	// is trusted on.
	Proven   []string `json:"proven"`
	Unproven []string `json:"unproven"`
}

// FenceVerdict decides what one fence attempt proved.
//
// Four things have to hold, and the order below is the order they are checked
// in, because each later one is meaningless without the one before:
//
//  1. the controller is this server's,
//  2. it took the request to cut the power, which is always sent: a controller
//     saying the power is already off is not a reason to skip the one action
//     that would settle whether it is telling the truth,
//  3. it answered Off twice after that request, the second time after the
//     settle wait,
//  4. the server itself has said nothing since the request went out, for at
//     least as long as this product calls a node offline.
//
// Anything else is unknown. The cases that look most like success are the ones
// worth naming: a request the controller accepted and never carried out, a
// controller that shares its server's power supply and went quiet with it, and
// a controller that reports the power off about a machine that is running. All
// three read exactly like a fence from the outside and none of them is one.
//
// The third is why the cut is always sent. It used to be the reason for not
// sending it.
func FenceVerdict(observation FenceObservation) FenceVerdictResult {
	verdict := FenceVerdictResult{Proven: []string{}, Unproven: []string{}}
	if !observation.Identity.Proven {
		verdict.Outcome = FenceRefused
		verdict.Unproven = append(verdict.Unproven,
			"the controller was not proven to belong to this server, so nothing was sent to it: "+observation.Identity.Evidence)
		return verdict
	}
	verdict.Proven = append(verdict.Proven, "the controller belongs to this server: "+observation.Identity.Evidence)
	verdict.Outcome = FenceUnknown

	switch {
	case observation.OffAccepted:
		verdict.Proven = append(verdict.Proven, "the controller took the request to switch the server off hard")
	default:
		// Not a return. A request this server could not get an answer to is
		// settled by reading the state, which is what the readings below are,
		// so a lost acknowledgement does not stop a fence being proven.
		reason := "the controller did not acknowledge the request to switch the server off"
		if observation.OffError != "" {
			reason += ": " + observation.OffError
		}
		verdict.Unproven = append(verdict.Unproven, reason)
	}

	// The sentence the whole item exists for.
	if len(observation.Reads) < 2 {
		verdict.Unproven = append(verdict.Unproven, fmt.Sprintf(
			"the power state was read %s after the request; an accepted request is not proof, so the state has to be read twice, the second time after the %s settle wait",
			readingCount(len(observation.Reads)), ageWords(FenceSettleWait)))
		verdict.Unproven = append(verdict.Unproven, unreadWords(observation.Reads)...)
		return verdict
	}

	// Every line below says what the controller reported, never what the
	// machine is doing. Nothing in a fence reads the machine, so a line of this
	// record that states the server's condition as a fact is a line this
	// product cannot stand behind: one said "it is still on. It took the
	// request and the server is running", which in a run where the cut was
	// carried out and the controller misreported it was simply false.
	off := 0
	for index, read := range observation.Reads {
		switch {
		case read.State == PowerOff:
			off++
		case read.State == "":
			verdict.Unproven = append(verdict.Unproven, fmt.Sprintf(
				"reading %d: the controller stopped answering (%s). A controller that shares its server's power supply goes quiet when the server does, which looks exactly like a server that is off and is not the same thing",
				index+1, plainError(read.Error)))
		default:
			verdict.Unproven = append(verdict.Unproven, fmt.Sprintf(
				"reading %d: the controller reports the server is %s. It took the request and is still not reporting the power off",
				index+1, read.State))
		}
	}
	if off == len(observation.Reads) {
		verdict.Proven = append(verdict.Proven, fmt.Sprintf(
			"the controller reported the power off %s, the last of them %s after the request",
			readingCount(off), ageWords(observation.Reads[len(observation.Reads)-1].At.Sub(observation.SentAt))))
	}

	silent, silence := agentSilence(observation)
	if silent {
		verdict.Proven = append(verdict.Proven, silence)
	} else {
		verdict.Unproven = append(verdict.Unproven, silence)
	}

	if off == len(observation.Reads) {
		verdict.Unproven = append(verdict.Unproven, NothingReadTheServer)
		if silent {
			verdict.Outcome = FenceProven
		}
	}
	return verdict
}

// agentSilence reads the fourth leg: the server itself has to have stopped
// speaking. It is the one leg that does not come from the controller, which is
// why a controller that lies cannot produce it on its own.
//
// What it is not is evidence about power. A cut uplink, a stopped agent, a full
// disk and a crashed process all produce exactly this silence, so a partition
// satisfies this leg for free while the host runs.
//
// Measured, against a controller that accepted the request to cut the power,
// discarded it, and reported the power off anyway: the controller was proven to
// belong to the server, it took the request, it reported off twice, and a
// stopped agent supplied this leg. The fence read proven. Over the whole
// window either side of that verdict, the old primary's link was up, it held
// the service address, ARP for that address resolved to its own card, and its
// database was alive and answering queries. The promote then ran and made a
// second primary. What kept clients off it was the agent on the destination
// host refusing to add an address another host was still answering for --
// several steps later, and the only step in the procedure that asks the
// network anything about the host this run was supposed to have stopped.
//
// So all four legs can be true of a machine that is running, three of them on
// the word of one controller and the fourth on an absence of signal. Nothing
// here is wrong; what is missing is any reading of the machine itself, and this
// comment is here so that the next person to reason about the guarantee starts
// from what it does not cover. docs/dr-failover.md sets out the same case for
// whoever reads a fence at three in the morning.
func agentSilence(observation FenceObservation) (bool, string) {
	wanted := observation.SilenceWanted
	if wanted <= 0 {
		wanted = FenceSilenceWanted
	}
	if !observation.AgentEverSeen || observation.AgentLastSeen.IsZero() {
		return true, "this server has never reported, so there is nothing of its own still arriving"
	}
	if observation.AgentLastSeen.After(observation.SentAt) {
		return false, fmt.Sprintf(
			"this server is still reporting: its agent was heard %s after the request went out, while the controller says the power is off. The two disagree, so neither is believed",
			ageWords(observation.AgentLastSeen.Sub(observation.SentAt)))
	}
	quiet := observation.Now.Sub(observation.AgentLastSeen)
	if quiet < wanted {
		return false, fmt.Sprintf(
			"this server was last heard %s ago, and it has to be quiet for %s before its silence says anything; a node sends a heartbeat every few seconds, so one missed beat is not silence",
			ageWords(quiet), ageWords(wanted))
	}
	return true, fmt.Sprintf("this server has said nothing for %s, which is past the %s this product calls a node offline", ageWords(quiet), ageWords(wanted))
}

// unreadWords says what happened to a reading that was attempted and failed,
// where there were not enough of them to judge.
func unreadWords(reads []PowerRead) []string {
	words := []string{}
	for index, read := range reads {
		if read.State == "" {
			words = append(words, fmt.Sprintf("reading %d: the controller stopped answering (%s). A controller that shares its server's power supply goes quiet when the server does", index+1, plainError(read.Error)))
		}
	}
	return words
}

func plainError(message string) string {
	if strings.TrimSpace(message) == "" {
		return "it gave no reason"
	}
	return message
}

func readingCount(count int) string {
	switch count {
	case 0:
		return "no times"
	case 1:
		return "once"
	case 2:
		return "twice"
	default:
		return fmt.Sprintf("%d times", count)
	}
}

// ---- the record of one attempt ----

// FenceAttempt is one thing this server asked a controller to do, and what came
// of it. It is the record a person reads afterwards and the record an examiner
// reads a year later, so it carries the evidence and not only the outcome.
type FenceAttempt struct {
	ID     string `json:"id"`
	NodeID string `json:"nodeId"`
	// RunID is the procedure this belonged to, empty for an attempt an operator
	// made on its own.
	RunID string `json:"runId,omitempty"`
	// StepKey is the idempotency key of the procedure step that asked, empty
	// for an attempt a person made directly. One step makes one attempt.
	StepKey string `json:"stepKey,omitempty"`
	// Action is one of PowerActions.
	Action string `json:"action"`
	// Outcome is FenceProven, FenceUnknown, FenceRefused or FencePoweredOn.
	Outcome  string        `json:"outcome"`
	Identity IdentityCheck `json:"identity"`
	Reads    []PowerRead   `json:"reads"`
	// Proven and Unproven are the sentences the screen shows. See
	// FenceVerdictResult.
	Proven      []string  `json:"proven"`
	Unproven    []string  `json:"unproven"`
	RequestedBy string    `json:"requestedBy"`
	Reason      string    `json:"reason,omitempty"`
	StartedAt   time.Time `json:"startedAt"`
	// SentAt is when this server recorded that it was about to send the request
	// that changes the power. Zero on an attempt that never got that far, which
	// is a reading or a refusal.
	SentAt time.Time `json:"sentAt,omitzero"`
	// FinishedAt is zero until the outcome is recorded.
	FinishedAt time.Time `json:"finishedAt,omitzero"`
}

// Sending is this attempt as it is recorded before the request goes out. What
// it says is what a reader finds if nothing is ever recorded after it, so it
// says the request may have been carried out and never that nothing happened.
func (a FenceAttempt) Sending(at time.Time) FenceAttempt {
	a.Outcome, a.SentAt = FenceUnknown, at
	a.Unproven = append(slices.Clone(a.Unproven),
		"the request was recorded as going out and no outcome has been recorded since. It is still under way, or "+
			"KloudView stopped or lost its database before the answer was written down. The controller may have carried it "+
			"out. It is not sent again by itself: read the power state, or go and look at the server")
	return a
}

// ---- names the rest of the product uses ----

// AuditPowerFencing is the action of an event that records a change to a
// server's power, or a refusal to change it. Who cut which server's power,
// when, why, and what was taken as proof is exactly what a bank is examined on,
// so it is an action of its own rather than a line in a general log.
const AuditPowerFencing = "power-fencing"

// AuditDeclareAuthority is the action of an event that records a change to who
// may declare a disaster, or to anything a declaration would reach: a group's
// declarers, a node's management controller, a group's traffic settings, and
// the credential references any of them name.
const AuditDeclareAuthority = "declare-authority"

// DeclareAuthority is the permission action those changes need, separate from
// the one that edits a protection group. Somebody who may correct a group's
// description is not thereby somebody who may decide which server gets
// switched off, or add themselves to the list of people who can declare a
// disaster.
const DeclareAuthority = "declare-authority"

// PowerFencingAttestGrant is the grant a person needs to record at a rack
// that a server is off. It is named here, with the words a refusal and a
// readiness gap both use, so the API's own constant and every sentence about
// it cannot drift apart.
const PowerFencingAttestGrant = "power-fencing:attest"

// AuditDisasterDeclaration is the action of an event that records somebody
// declaring that a group's site or server is lost, somebody else approving it,
// or either of them taking it back. Who declared, who approved, when, in whose
// words, against what evidence, and whether it was a drill is the first thing
// an examiner asks about a recovery, so it is an action of its own rather than
// a line in a general log.
const AuditDisasterDeclaration = "disaster-declaration"

// AuditFenceAttestation is the action of an event that records one person's
// word that a server is off or isolated. It is an action of its own because it
// is the one place a recovery rests on a person rather than on a reading, and
// an examiner asks about those first.
const AuditFenceAttestation = "fence-attestation"
