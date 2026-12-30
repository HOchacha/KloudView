package domain

import (
	"strings"
	"testing"
	"time"
)

var fenceNow = time.Date(2026, 12, 29, 3, 0, 0, 0, time.UTC)

// provenIdentity is a controller tied to its server, so a test about the power
// readings is about the power readings.
func provenIdentity() IdentityCheck {
	return IdentityCheck{Proven: true, Evidence: "the controller reports 00:1b:21:aa:bb:cc, which node-01 has also reported", Matched: "001b21aabbcc"}
}

// offReads is the two readings a fence takes: one at once, one after the
// settle wait.
func offReads(first, second string) []PowerRead {
	return []PowerRead{
		{At: fenceNow.Add(-20 * time.Second), State: first},
		{At: fenceNow.Add(-5 * time.Second), State: second},
	}
}

func fenceObservation(reads []PowerRead) FenceObservation {
	return FenceObservation{
		Identity:      provenIdentity(),
		OffAccepted:   true,
		Reads:         reads,
		AgentEverSeen: true,
		AgentLastSeen: fenceNow.Add(-10 * time.Minute),
		SentAt:        fenceNow.Add(-25 * time.Second),
		Now:           fenceNow,
		SilenceWanted: FenceSilenceWanted,
	}
}

// What it takes to say fenced: the controller belongs to this server, it said
// off, it said off again after the wait, and the server has not spoken since
// the request went out.
func TestFencedIsSaidOnlyWhenAllFourThingsHold(t *testing.T) {
	verdict := FenceVerdict(fenceObservation(offReads(PowerOff, PowerOff)))
	if verdict.Outcome != FenceProven {
		t.Fatalf("outcome = %s, want %s; proven %v, unproven %v", verdict.Outcome, FenceProven, verdict.Proven, verdict.Unproven)
	}
	// All four hold, and none of them is a reading of the server.
	if len(verdict.Unproven) != 1 || verdict.Unproven[0] != NothingReadTheServer {
		t.Fatalf("a fence that rests on its controller's word leaves %v open", verdict.Unproven)
	}
	if len(verdict.Proven) != 4 {
		t.Fatalf("proven = %v, want the four things", verdict.Proven)
	}
}

// The sentence this whole item exists for. A controller that took the request
// has said nothing about what happened to the server.
func TestAnAcceptedRequestIsNotProof(t *testing.T) {
	observation := fenceObservation(nil)
	verdict := FenceVerdict(observation)
	if verdict.Outcome != FenceUnknown {
		t.Fatalf("outcome = %s, want %s", verdict.Outcome, FenceUnknown)
	}
	if !mentions(verdict.Unproven, "accepted") {
		t.Fatalf("unproven = %v; it does not say an accepted request proves nothing", verdict.Unproven)
	}
}

// One reading is not two. A server reports Off for a moment while it is still
// writing, so the second reading after the settle wait is what says it stayed
// off.
func TestOneReadingIsNotEnough(t *testing.T) {
	observation := fenceObservation([]PowerRead{{At: fenceNow.Add(-5 * time.Second), State: PowerOff}})
	if verdict := FenceVerdict(observation); verdict.Outcome != FenceUnknown {
		t.Fatalf("outcome = %s with one reading, want %s", verdict.Outcome, FenceUnknown)
	}
}

// The case the brief names: a controller that shares its server's power supply
// and goes quiet with it. Nothing proves the server is off, so nothing says it
// is, however much it looks like it.
func TestAControllerThatStopsAnsweringIsUnknownAndNeverFenced(t *testing.T) {
	observation := fenceObservation([]PowerRead{
		{At: fenceNow.Add(-20 * time.Second), State: PowerOff},
		{At: fenceNow.Add(-5 * time.Second), Error: "dial tcp 192.0.2.10:443: connect: no route to host"},
	})
	verdict := FenceVerdict(observation)
	if verdict.Outcome != FenceUnknown {
		t.Fatalf("outcome = %s, want %s", verdict.Outcome, FenceUnknown)
	}
	if !mentions(verdict.Unproven, "stopped answering") || !mentions(verdict.Unproven, "shares") {
		t.Fatalf("unproven = %v; it does not say the controller stopped answering and may share the server's power", verdict.Unproven)
	}
}

// A controller that never answered at all, before or after. The request may
// not even have arrived.
func TestAControllerThatNeverAnsweredIsUnknown(t *testing.T) {
	observation := fenceObservation([]PowerRead{
		{At: fenceNow.Add(-20 * time.Second), Error: "i/o timeout"},
		{At: fenceNow.Add(-5 * time.Second), Error: "i/o timeout"},
	})
	if verdict := FenceVerdict(observation); verdict.Outcome != FenceUnknown {
		t.Fatalf("outcome = %s, want %s", verdict.Outcome, FenceUnknown)
	}
}

// A controller that says the server is on after being told to switch it off
// has accepted a request and done nothing. That is worse than silence, because
// a product that read it as success would start the replacement.
func TestAControllerThatSaysOnAfterTheOffIsUnknown(t *testing.T) {
	for _, reads := range [][]PowerRead{
		offReads(PowerOn, PowerOff),
		offReads(PowerOff, PowerOn),
		offReads(PowerOn, PowerOn),
		offReads("PoweringOff", PowerOff),
	} {
		verdict := FenceVerdict(fenceObservation(reads))
		if verdict.Outcome != FenceUnknown {
			t.Errorf("reads %v gave %s, want %s", reads, verdict.Outcome, FenceUnknown)
		}
	}
	verdict := FenceVerdict(fenceObservation(offReads(PowerOn, PowerOn)))
	if !mentions(verdict.Unproven, "reports the server is On") {
		t.Fatalf("unproven = %v; it does not say what the controller reported", verdict.Unproven)
	}
	// And it says it as the controller's report, not as the server's condition.
	// Nothing in a fence reads the machine: this line used to end "it is still
	// on. It took the request and the server is running", which in a run where
	// the cut was carried out and the controller misreported it was false.
	if mentions(verdict.Unproven, "the server is running") {
		t.Fatalf("unproven = %v; it states the machine's condition, which no fence can read", verdict.Unproven)
	}
}

// The controller says off and the node is still sending reports. They cannot
// both be right, so neither is believed.
func TestAControllerAndANodeThatDisagreeAreUnknown(t *testing.T) {
	observation := fenceObservation(offReads(PowerOff, PowerOff))
	observation.AgentLastSeen = fenceNow.Add(-2 * time.Second)
	verdict := FenceVerdict(observation)
	if verdict.Outcome != FenceUnknown {
		t.Fatalf("outcome = %s, want %s", verdict.Outcome, FenceUnknown)
	}
	if !mentions(verdict.Unproven, "still reporting") {
		t.Fatalf("unproven = %v; it does not say the node is still reporting", verdict.Unproven)
	}
}

// Silence that is not yet long enough is not silence. A node heartbeats every
// ten seconds, so one missed beat says nothing.
func TestSilenceShorterThanTheWindowIsNotYetProof(t *testing.T) {
	observation := fenceObservation(offReads(PowerOff, PowerOff))
	observation.SentAt = fenceNow.Add(-5 * time.Second)
	observation.AgentLastSeen = fenceNow.Add(-6 * time.Second)
	if verdict := FenceVerdict(observation); verdict.Outcome != FenceUnknown {
		t.Fatalf("outcome = %s after five seconds of silence, want %s", verdict.Outcome, FenceUnknown)
	}
}

// Nothing is sent to a controller that is not proven to belong to the server,
// and the verdict says so rather than reading the power state as an answer
// about this server.
func TestAnUnprovenIdentityRefusesBeforeAnythingIsSent(t *testing.T) {
	observation := fenceObservation(offReads(PowerOff, PowerOff))
	observation.Identity = IdentityCheck{Evidence: "the controller reports 00:1b:21:ff:ff:ff, which node-01 has never reported"}
	observation.OffAccepted = false
	observation.Reads = nil
	verdict := FenceVerdict(observation)
	if verdict.Outcome != FenceRefused {
		t.Fatalf("outcome = %s, want %s", verdict.Outcome, FenceRefused)
	}
	if !mentions(verdict.Unproven, "never reported") {
		t.Fatalf("unproven = %v; it does not carry the identity evidence", verdict.Unproven)
	}
	if mentions(verdict.Proven, "off") {
		t.Fatalf("a refused fence claims %v", verdict.Proven)
	}
}

// A controller that refused the request outright: the record says the request
// failed, and the state is still unknown, because a refusal from a controller
// is not a statement about the server.
func TestARefusedRequestIsUnknownAndNamesTheRefusal(t *testing.T) {
	observation := fenceObservation(nil)
	observation.OffAccepted = false
	observation.OffError = "the controller answered 401"
	verdict := FenceVerdict(observation)
	if verdict.Outcome != FenceUnknown {
		t.Fatalf("outcome = %s, want %s", verdict.Outcome, FenceUnknown)
	}
	if !mentions(verdict.Unproven, "401") {
		t.Fatalf("unproven = %v; it does not carry what the controller said", verdict.Unproven)
	}
}

// ---- identity ----

// The proof that a controller belongs to a server: the network interfaces the
// controller reports for it are interfaces the server itself has reported.
func TestAControllerIsTiedToItsServerByAnInterfaceTheyBothReport(t *testing.T) {
	check := CheckPowerControllerIdentity(
		ControllerIdentity{MACAddresses: []string{"00:1B:21:AA:BB:CC", "00:00:00:00:00:00"}, UUID: "4c4c4544-0043", Serial: "ABC123"},
		NodeIdentity{MACAddresses: []string{"00:1b:21:aa:bb:cc", "02:42:ac:11:00:02"}, ReportedAt: fenceNow.Add(-time.Minute)},
		"node-01")
	if !check.Proven {
		t.Fatalf("identity not proven: %s", check.Evidence)
	}
	if !strings.Contains(check.Evidence, "00:1b:21:aa:bb:cc") {
		t.Fatalf("evidence = %q; it does not name what matched", check.Evidence)
	}
	// What the controller says about itself is recorded beside the proof, so a
	// person can check it against an asset register, but it is not the proof.
	if !strings.Contains(check.Evidence, "ABC123") {
		t.Fatalf("evidence = %q; it does not record the serial the controller reports", check.Evidence)
	}
}

// Separators and case differ between a BMC's inventory and Linux's. The same
// interface written two ways is the same interface.
func TestAnInterfaceIsMatchedHoweverItIsWritten(t *testing.T) {
	for _, reported := range []string{"00-1B-21-AA-BB-CC", "001b21aabbcc", "00:1b:21:aa:bb:cc", " 00:1B:21:AA:BB:CC "} {
		check := CheckPowerControllerIdentity(
			ControllerIdentity{MACAddresses: []string{reported}},
			NodeIdentity{MACAddresses: []string{"00:1b:21:aa:bb:cc"}, ReportedAt: fenceNow},
			"node-01")
		if !check.Proven {
			t.Errorf("%q did not match: %s", reported, check.Evidence)
		}
	}
}

// The failure this check exists for: a controller record copied from another
// server and never corrected. Nothing it reports is anything this server has.
func TestAControllerThatBelongsToAnotherServerIsRefusedAndSaysSo(t *testing.T) {
	check := CheckPowerControllerIdentity(
		ControllerIdentity{MACAddresses: []string{"00:1b:21:ff:ff:ff"}, Serial: "XYZ999"},
		NodeIdentity{MACAddresses: []string{"00:1b:21:aa:bb:cc"}, ReportedAt: fenceNow},
		"node-01")
	if check.Proven {
		t.Fatal("a controller reporting no interface this server has was accepted")
	}
	if !strings.Contains(check.Evidence, "another server") {
		t.Fatalf("evidence = %q; it does not warn that the controller may be another server's", check.Evidence)
	}
}

// Neither side having anything to compare is refused, and the evidence says
// which side is missing, because the two have different fixes.
func TestAnIdentityWithNothingToCompareIsRefusedAndNamesWhichSide(t *testing.T) {
	noController := CheckPowerControllerIdentity(
		ControllerIdentity{MACAddresses: []string{"00:00:00:00:00:00", ""}, UUID: "4c4c4544"},
		NodeIdentity{MACAddresses: []string{"00:1b:21:aa:bb:cc"}, ReportedAt: fenceNow},
		"node-01")
	if noController.Proven || !strings.Contains(noController.Evidence, "the controller reports no") {
		t.Fatalf("a controller reporting no usable interface: proven %v, %q", noController.Proven, noController.Evidence)
	}
	noNode := CheckPowerControllerIdentity(
		ControllerIdentity{MACAddresses: []string{"00:1b:21:aa:bb:cc"}},
		NodeIdentity{},
		"node-01")
	if noNode.Proven || !strings.Contains(noNode.Evidence, "node-01 has reported no") {
		t.Fatalf("a node that reported no interface: proven %v, %q", noNode.Proven, noNode.Evidence)
	}
}

// ---- what a controller may be asked to do ----

// The closed list. A controller is asked to read its power state, to switch
// off hard, and -- for a failback, which is a separate decision -- to switch
// on. Nothing else, so no procedure can ask one to reboot a server, mount
// media or reset itself.
func TestAControllerIsAskedOnlyThreeThings(t *testing.T) {
	want := []string{PowerActionOff, PowerActionOn, PowerActionRead}
	got := PowerActions()
	if len(got) != len(want) {
		t.Fatalf("actions = %v, want %v", got, want)
	}
	for i, action := range want {
		if got[i] != action {
			t.Fatalf("actions = %v, want %v", got, want)
		}
	}
	for _, action := range []string{"reset", "ForceRestart", "GracefulShutdown", "Nmi", "", "*"} {
		if PowerActionAllowed(action) {
			t.Errorf("%q is an action a controller may be asked for", action)
		}
	}
}

// A controller an operator could record but this server cannot act through.
// Recording it is how the gap reaches the screen; acting through it is refused
// with the reason, never silently skipped.
func TestAnIPMIControllerIsRecordedAndNeverActedOn(t *testing.T) {
	if !ControllerIPMI.Valid() {
		t.Fatal("an IPMI controller cannot be recorded, so the gap cannot be written down")
	}
	if ControllerIPMI.CutsPower() {
		t.Fatal("this server claims it can cut power through IPMI")
	}
	if !ControllerRedfish.CutsPower() {
		t.Fatal("this server claims it cannot cut power through Redfish")
	}
	if !strings.Contains(ControllerIPMI.WhyNoPower(), "ipmitool") {
		t.Fatalf("the reason an IPMI controller cannot be used is %q", ControllerIPMI.WhyNoPower())
	}
	if ControllerRedfish.WhyNoPower() != "" {
		t.Fatalf("Redfish carries a reason it cannot be used: %q", ControllerRedfish.WhyNoPower())
	}
}

func mentions(lines []string, phrase string) bool {
	for _, line := range lines {
		if strings.Contains(line, phrase) {
			return true
		}
	}
	return false
}

// A request whose answer never came back. The power may well be off; what is
// not known is whether the controller heard. Sending it again is the one thing
// that must not happen -- a second request to a controller that did act is a
// second power cut on a server somebody may by then have brought back up -- so
// the question is settled by reading the state, and two readings that say off
// with a silent server are a fence whether or not the answer arrived.
func TestALostAcknowledgementIsSettledByTheReadings(t *testing.T) {
	observation := fenceObservation(offReads(PowerOff, PowerOff))
	observation.OffAccepted = false
	observation.OffError = "the controller stopped answering before it said whether it took the request"
	verdict := FenceVerdict(observation)
	if verdict.Outcome != FenceProven {
		t.Fatalf("outcome = %s, want %s; proven %v, unproven %v", verdict.Outcome, FenceProven, verdict.Proven, verdict.Unproven)
	}
	// And the record still carries what was not known, because a proven fence
	// with a lost acknowledgement is not the same story as a clean one.
	if !mentions(verdict.Unproven, "did not acknowledge") {
		t.Fatalf("unproven = %v; a proven fence must still say the acknowledgement was lost", verdict.Unproven)
	}
}

// The same lost answer, with the server still reporting. Nothing is proven and
// nothing is sent again: this is the state that has to go to a person.
func TestALostAcknowledgementWithAServerStillReportingIsUnknown(t *testing.T) {
	observation := fenceObservation(offReads(PowerOff, PowerOff))
	observation.OffAccepted = false
	observation.AgentLastSeen = fenceNow.Add(-2 * time.Second)
	if verdict := FenceVerdict(observation); verdict.Outcome != FenceUnknown {
		t.Fatalf("outcome = %s, want %s", verdict.Outcome, FenceUnknown)
	}
}

// A server the controller reports off is sent the cut anyway, and what it said
// beforehand is recorded beside the fence without counting towards it.
//
// This test asserted the opposite, and the behaviour it asserted was a hole:
// a controller reporting off was not sent a request, the observation recorded
// the request as accepted regardless, and the reading taken before the request
// stood in for one after it. See
// TestAControllerSayingThePowerWasAlreadyOffProvesNothingByItself for what that
// cost in a live run. A record saying "nothing was sent" was honest about the
// action and wrong about what it proved.
func TestAServerTheControllerSaysIsOffIsStillSentTheCut(t *testing.T) {
	observation := fenceObservation(offReads(PowerOff, PowerOff))
	observation.AlreadyOff = true
	verdict := FenceVerdict(observation)
	if verdict.Outcome != FenceProven {
		t.Fatalf("outcome = %s, want %s; unproven %v", verdict.Outcome, FenceProven, verdict.Unproven)
	}
	if mentions(verdict.Proven, "nothing was sent") {
		t.Fatalf("the verdict counts a request nobody sent: %v", verdict.Proven)
	}
	if !mentions(verdict.Proven, "took the request") {
		t.Fatalf("the verdict does not rest on a request that was sent: %v", verdict.Proven)
	}
}

// A controller that reported the power off before anything was sent proves
// nothing by having said so. It used to prove everything: that reading was the
// reason not to send the cut, and then counted as the first of the two taken
// after the cut that was never sent.
//
// Measured in a lab, against a controller reporting off about a machine that
// was powered on for the whole run: the fence read proven, the standby was
// promoted, and nothing was sent to the old primary at any point. The only
// reason there was no second writer is that the lab had killed that host's
// database itself, for unrelated reasons.
func TestAControllerSayingThePowerWasAlreadyOffProvesNothingByItself(t *testing.T) {
	// What the old path recorded: nothing sent, and a reading from before the
	// request standing in for one after it.
	observation := fenceObservation([]PowerRead{{At: fenceNow.Add(-30 * time.Second), State: PowerOff}})
	observation.AlreadyOff = true
	observation.OffAccepted = false
	observation.OffError = "the controller refused the request: the system is already off"
	verdict := FenceVerdict(observation)
	if verdict.Outcome == FenceProven {
		t.Fatalf("a controller's word that the power was already off proved a fence: %v", verdict.Proven)
	}
	for _, line := range verdict.Proven {
		if strings.Contains(line, "nothing was sent") {
			t.Errorf("the verdict still counts a request nobody sent as proof: %q", line)
		}
	}
	if len(verdict.Unproven) == 0 {
		t.Fatal("nothing says why this is not a fence")
	}

	// And a cut that really was sent, to a machine the controller had said was
	// already off, is an ordinary fence: AlreadyOff is recorded beside it and
	// changes nothing. A host that had genuinely gone before the run started is
	// the common disaster, and it must still be fenceable without two people.
	sent := fenceObservation(offReads(PowerOff, PowerOff))
	sent.AlreadyOff = true
	if proven := FenceVerdict(sent); proven.Outcome != FenceProven {
		t.Fatalf("a cut that was sent and read back off is not a fence: %v %v", proven.Proven, proven.Unproven)
	}
}
