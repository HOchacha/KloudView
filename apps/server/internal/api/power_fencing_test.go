package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// nodeMAC is the interface the node reports and, on a controller that really
// is its controller, the one the controller reports too.
const nodeMAC = "00:1b:21:aa:bb:cc"

// controllerPassword is what the fake demands, and what no answer, log, record
// or error this server produces may ever contain.
const controllerPassword = "Sgk8s!ecret-controller"

// fenceFixture is a server with one node whose agent has reported an
// interface, a credential directory holding the controller's login, and a
// controller record pointing at a fake.
type fenceFixture struct {
	t       *testing.T
	memory  *store.Memory
	server  *Server
	handler http.Handler
	nodeID  string
	agent   enrollResponse
	fake    *redfishFake
}

func newFenceFixture(t *testing.T, macs ...string) *fenceFixture {
	t.Helper()
	if len(macs) == 0 {
		macs = []string{nodeMAC}
	}
	memory := store.NewMemory()
	server := New(memory, "test-token", "")
	// The fakes live on loopback, which the address rules refuse everywhere
	// else. Nothing in the configuration can do this.
	server.outbound = loopbackGuard()
	// The settle wait between the two power readings, cut down so a test is not
	// ten seconds of sleeping. The real one is domain.FenceSettleWait.
	server.fenceSettle = 5 * time.Millisecond
	f := &fenceFixture{t: t, memory: memory, server: server, handler: server.Handler()}
	f.fake = startRedfishFake(t, macs...)
	server.credentials = credentialDir(t, map[string]string{
		"bmc-seoul":    "username = kloudview-fence\npassword = " + controllerPassword + "\n",
		"bmc-seoul-ca": string(f.fake.CAPEM),
	})
	f.agent = f.enrol("node-01")
	f.nodeID = f.agent.Agent.NodeID
	f.reportInterfaces(nodeMAC)
	f.putController(f.controllerBody(""))
	return f
}

func (f *fenceFixture) enrol(hostname string) enrollResponse {
	f.t.Helper()
	body := `{"token":"test-token","hostname":"` + hostname + `","version":"0.1.0","protocolVersion":"1","capabilities":["inventory","services"]}`
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/agents/enroll", strings.NewReader(body)))
	if recorder.Code != http.StatusCreated {
		f.t.Fatalf("enrol = %d %s", recorder.Code, recorder.Body.String())
	}
	var response enrollResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		f.t.Fatal(err)
	}
	return response
}

// reportInterfaces is the node saying what network interfaces it has, which is
// the one fact about the server that both it and its controller can see.
func (f *fenceFixture) reportInterfaces(macs ...string) {
	f.t.Helper()
	rows := make([]string, 0, len(macs))
	for index, mac := range macs {
		rows = append(rows, fmt.Sprintf(`{"name":"eno%d","mac":%q,"addresses":["192.0.2.%d/24"]}`, index+1, mac, 11+index))
	}
	body := `{"hostname":"node-01","interfaces":[` + strings.Join(rows, ",") + `]}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/inventory", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+f.agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		f.t.Fatalf("inventory = %d %s", recorder.Code, recorder.Body.String())
	}
}

func (f *fenceFixture) controllerBody(extra string) string {
	address := strings.TrimPrefix(f.fake.URL, "https://")
	return fmt.Sprintf(`{"kind":"redfish","address":%q,"verify":"ca","caRef":"bmc-seoul-ca","serverName":"bmc.example.invalid","credentialRef":"bmc-seoul"%s}`, address, extra)
}

func (f *fenceFixture) as(subject, method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("X-KloudView-Subject", subject)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

func (f *fenceFixture) call(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.as("admin", method, path, body)
}

func (f *fenceFixture) putController(body string) {
	f.t.Helper()
	got := f.call(http.MethodPut, "/api/v1/power-controllers/"+f.nodeID, body)
	if got.Code != http.StatusOK && got.Code != http.StatusCreated {
		f.t.Fatalf("put controller = %d %s", got.Code, got.Body.String())
	}
}

// silent makes the node look as though it has stopped reporting, which is what
// a server whose power has been cut does. The fourth leg of the proof rests on
// it, so every test that wants a proven fence has to arrange it.
func (f *fenceFixture) silent(ago time.Duration) {
	f.t.Helper()
	agent, ok := f.memory.Agent(f.agent.Agent.ID)
	if !ok {
		f.t.Fatal("no agent")
	}
	agent.LastSeenAt = time.Now().UTC().Add(-ago)
	f.memory.UpsertAgent(agent)
}

// attempts is what this server has on record about the node's power.
func (f *fenceFixture) attempts() []domain.FenceAttempt {
	f.t.Helper()
	attempts, err := f.server.fenceAttempts.FenceAttempts(context.Background(), f.nodeID)
	if err != nil {
		f.t.Fatal(err)
	}
	return attempts
}

// fence asks for the power to be cut and returns what the API answered.
func (f *fenceFixture) fence() (int, domain.FenceAttempt) {
	f.t.Helper()
	got := f.call(http.MethodPost, "/api/v1/power-controllers/"+f.nodeID+"/fence", `{"reason":"node-01 does not answer and its replacement has to start"}`)
	var attempt domain.FenceAttempt
	if got.Body.Len() > 0 {
		_ = json.Unmarshal(got.Body.Bytes(), &attempt)
	}
	return got.Code, attempt
}

// The day this exists for: a server that does not answer, its power cut, and
// the product able to say the server cannot write.
func TestAServerIsFencedWhenTheControllerSaysOffTwiceAndTheServerIsQuiet(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	code, attempt := f.fence()
	if code != http.StatusOK {
		t.Fatalf("fence = %d", code)
	}
	if attempt.Outcome != domain.FenceProven {
		t.Fatalf("outcome = %s\nproven: %v\nunproven: %v", attempt.Outcome, attempt.Proven, attempt.Unproven)
	}
	if resets := f.fake.sawResets(); len(resets) != 1 || resets[0] != "ForceOff" {
		t.Fatalf("the controller was asked for %v, want one ForceOff", resets)
	}
	if f.fake.powerState() != "Off" {
		t.Fatalf("the server is %s", f.fake.powerState())
	}
	if len(attempt.Reads) != 2 {
		t.Fatalf("the power state was read %d times, want twice", len(attempt.Reads))
	}
	if !attempt.Identity.Proven || !strings.Contains(attempt.Identity.Evidence, nodeMAC) {
		t.Fatalf("identity = %+v", attempt.Identity)
	}
}

// A controller that takes the request and leaves the server running. From the
// outside this is indistinguishable from a working fence until the state is
// read, which is why the state is read.
func TestAControllerThatAcceptsAndDoesNothingIsNotAFence(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	f.fake.set(func(fake *redfishFake) { fake.acceptAndDoNothing = true })
	code, attempt := f.fence()
	if code != http.StatusOK {
		t.Fatalf("fence = %d", code)
	}
	if attempt.Outcome != domain.FenceUnknown {
		t.Fatalf("outcome = %s, want %s; proven %v", attempt.Outcome, domain.FenceUnknown, attempt.Proven)
	}
	if !mentionsAny(attempt.Unproven, "reports the server is On") {
		t.Fatalf("unproven = %v", attempt.Unproven)
	}
}

// A controller that shares its server's power supply and goes down with it.
// The brief names this one: it is unknown, never fenced.
func TestAControllerThatDiesWithThePowerIsUnknown(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	f.fake.set(func(fake *redfishFake) { fake.dieOnReset = true })
	code, attempt := f.fence()
	if code != http.StatusOK {
		t.Fatalf("fence = %d", code)
	}
	if attempt.Outcome != domain.FenceUnknown {
		t.Fatalf("outcome = %s, want %s", attempt.Outcome, domain.FenceUnknown)
	}
	if !mentionsAny(attempt.Unproven, "stopped answering") || !mentionsAny(attempt.Unproven, "shares") {
		t.Fatalf("unproven = %v; it does not explain that a controller can die with its server", attempt.Unproven)
	}
}

// A controller that never answers at all. Nothing was proven and nothing was
// sent that anybody can account for.
func TestAControllerThatIsDownIsUnknownAndNothingIsClaimed(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	f.fake.set(func(fake *redfishFake) { fake.dead = true })
	code, attempt := f.fence()
	if code != http.StatusOK {
		t.Fatalf("fence = %d %+v", code, attempt)
	}
	if attempt.Outcome == domain.FenceProven {
		t.Fatalf("a controller that never answered produced %s", attempt.Outcome)
	}
	if len(attempt.Proven) != 0 && mentionsAny(attempt.Proven, "power off") {
		t.Fatalf("proven = %v", attempt.Proven)
	}
}

// The controller the record names belongs to another server. Nothing is sent to
// it at all: the point of the check is that it happens before the power goes.
func TestAControllerThatBelongsToAnotherServerIsNeverSentAnything(t *testing.T) {
	f := newFenceFixture(t, "00:1b:21:ff:ff:ff")
	f.silent(2 * time.Minute)
	code, attempt := f.fence()
	if code != http.StatusConflict {
		t.Fatalf("fence = %d %+v", code, attempt)
	}
	if attempt.Outcome != domain.FenceRefused {
		t.Fatalf("outcome = %s, want %s", attempt.Outcome, domain.FenceRefused)
	}
	if resets := f.fake.sawResets(); len(resets) != 0 {
		t.Fatalf("the controller was asked for %v; nothing may be sent to a controller that is not proven", resets)
	}
	if !mentionsAny(attempt.Unproven, "another server") {
		t.Fatalf("unproven = %v", attempt.Unproven)
	}
}

// Two servers report the address that ties the controller to this one: a cloned
// machine, or a card moved between chassis. The controller may be either's, so
// nothing is sent to it.
func TestAControllerTwoServersCouldOwnIsNeverSentAnything(t *testing.T) {
	f := newFenceFixture(t)
	other := f.enrol("node-02")
	f.memory.PutInventory(domain.AgentInventory{
		AgentID: other.Agent.ID, NodeID: other.Agent.NodeID, ObservedAt: time.Now().UTC(),
		Data: map[string]any{"interfaces": []any{map[string]any{"name": "eno1", "mac": strings.ToUpper(nodeMAC)}}},
	})
	f.silent(2 * time.Minute)
	code, attempt := f.fence()
	if code != http.StatusConflict || attempt.Outcome != domain.FenceRefused {
		t.Fatalf("fence = %d, outcome %s", code, attempt.Outcome)
	}
	if resets := f.fake.sawResets(); len(resets) != 0 {
		t.Fatalf("the controller was asked for %v; it may belong to the other server", resets)
	}
	if !mentionsAny(attempt.Unproven, "node-02 reports the same address") {
		t.Fatalf("unproven = %v", attempt.Unproven)
	}
}

// A node that has never reported an interface cannot be tied to any
// controller, and the refusal says what to do about it rather than leaving the
// operator to guess.
func TestANodeThatHasReportedNoInterfaceCannotBeFenced(t *testing.T) {
	f := newFenceFixture(t)
	f.reportInterfaces()
	f.silent(2 * time.Minute)
	code, attempt := f.fence()
	if code != http.StatusConflict || attempt.Outcome != domain.FenceRefused {
		t.Fatalf("fence = %d, outcome %s", code, attempt.Outcome)
	}
	if !mentionsAny(attempt.Unproven, "has reported no network interface") {
		t.Fatalf("unproven = %v", attempt.Unproven)
	}
	if resets := f.fake.sawResets(); len(resets) != 0 {
		t.Fatalf("the controller was asked for %v", resets)
	}
}

// A controller saying the power is off while the server is still reporting.
// The controller is not believed over the server: a node sends a heartbeat
// every few seconds, so a server that spoke a moment ago is a server that was
// running a moment ago, whatever its controller says now.
func TestAServerThatSpokeAMomentAgoIsNotFencedHoweverTheControllerAnswers(t *testing.T) {
	f := newFenceFixture(t)
	// The node reported at enrolment, which is a moment ago, as the fixture
	// leaves it.
	code, attempt := f.fence()
	if code != http.StatusOK {
		t.Fatalf("fence = %d", code)
	}
	if attempt.Outcome != domain.FenceUnknown {
		t.Fatalf("outcome = %s, want %s", attempt.Outcome, domain.FenceUnknown)
	}
	if !mentionsAny(attempt.Unproven, "quiet") {
		t.Fatalf("unproven = %v; it does not say the server has not been quiet long enough", attempt.Unproven)
	}
	// And the silence it is waiting for is named in seconds a person can act
	// on, not left as a number nobody can check.
	if !mentionsAny(attempt.Unproven, "30s") {
		t.Fatalf("unproven = %v; it does not say how long the silence has to be", attempt.Unproven)
	}
}

// A controller that presents a certificate that is not the one it was recorded
// with. A fence is the last thing that should be sent down a connection
// nobody authenticated.
func TestAControllerPresentingTheWrongCertificateIsRefused(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	other := startTLSFake(t, "bmc.example.invalid", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	f.server.credentials = credentialDir(t, map[string]string{
		"bmc-seoul":    "username = kloudview-fence\npassword = " + controllerPassword + "\n",
		"bmc-seoul-ca": string(other.CAPEM),
	})
	code, attempt := f.fence()
	if attempt.Outcome == domain.FenceProven {
		t.Fatalf("a controller with an unknown certificate was used: %d %+v", code, attempt)
	}
	if resets := f.fake.sawResets(); len(resets) != 0 {
		t.Fatalf("the controller was asked for %v over a connection nobody authenticated", resets)
	}
}

// A controller that redirects. A redirect is a second address nobody vetted,
// and a fence must not follow one.
func TestAControllerThatRedirectsIsRefused(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	f.fake.set(func(fake *redfishFake) { fake.redirectTo = "http://169.254.169.254/latest/meta-data/" })
	code, attempt := f.fence()
	if attempt.Outcome == domain.FenceProven {
		t.Fatalf("a controller that redirects produced a fence: %d %+v", code, attempt)
	}
	if resets := f.fake.sawResets(); len(resets) != 0 {
		t.Fatalf("the controller was asked for %v", resets)
	}
}

// A controller that hangs. The fence gives up inside its own limit and says
// nothing was proven, rather than holding the request open for ever.
func TestAControllerThatHangsIsGivenUpOnAndProvesNothing(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	f.server.fenceTimeout = 40 * time.Millisecond
	f.fake.set(func(fake *redfishFake) { fake.delay = 400 * time.Millisecond })
	start := time.Now()
	code, attempt := f.fence()
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the fence took %s", took)
	}
	if attempt.Outcome == domain.FenceProven {
		t.Fatalf("a controller that hangs produced a fence: %d %+v", code, attempt)
	}
}

// A controller that refuses the login. The 401 reaches the operator, and the
// password the controller quoted back does not.
func TestAControllerThatRefusesTheLoginSaysSoWithoutQuotingIt(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	f.fake.set(func(fake *redfishFake) { fake.unauthorised = true })
	code, attempt := f.fence()
	if attempt.Outcome == domain.FenceProven {
		t.Fatalf("a controller that refused the login produced a fence: %d", code)
	}
	rendered := plainJSON(attempt)
	if strings.Contains(rendered, controllerPassword) {
		t.Fatalf("the controller's answer carried the password back into the record: %s", rendered)
	}
}

// A blade chassis lists more than one system, and this server will not guess
// which one a record meant.
func TestAControllerWithMoreThanOneSystemIsRefusedUntilOneIsNamed(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	f.fake.set(func(fake *redfishFake) { fake.systems = 4 })
	code, attempt := f.fence()
	if attempt.Outcome == domain.FenceProven {
		t.Fatalf("a chassis with four systems produced a fence: %d", code)
	}
	if !mentionsAny(attempt.Unproven, "more than one system") {
		t.Fatalf("unproven = %v", attempt.Unproven)
	}
	if resets := f.fake.sawResets(); len(resets) != 0 {
		t.Fatalf("the controller was asked for %v", resets)
	}
}

// An IPMI controller is recorded so the gap is on the screen, and every power
// action through it is refused with the reason.
func TestAnIPMIControllerIsRecordedAndEveryPowerActionThroughItIsRefused(t *testing.T) {
	f := newFenceFixture(t)
	f.putController(`{"kind":"ipmi","address":"192.0.2.10:623","verify":"pin","pin":"sha256:` + strings.Repeat("ab", 32) + `","credentialRef":"bmc-seoul"}`)
	code, attempt := f.fence()
	if code != http.StatusConflict {
		t.Fatalf("fence through IPMI = %d %+v", code, attempt)
	}
	if !mentionsAny(attempt.Unproven, "ipmitool") {
		t.Fatalf("unproven = %v; it does not say why IPMI is not acted on", attempt.Unproven)
	}
}

// A node with no controller at all. The refusal says what is missing, because
// the answer is to record one, not to try again.
func TestANodeWithNoControllerIsRefusedPlainly(t *testing.T) {
	f := newFenceFixture(t)
	if err := f.memory.DeletePowerController(f.nodeID); err != nil {
		t.Fatal(err)
	}
	got := f.call(http.MethodPost, "/api/v1/power-controllers/"+f.nodeID+"/fence", `{"reason":"it does not answer"}`)
	if got.Code != http.StatusNotFound {
		t.Fatalf("fence with no controller = %d %s", got.Code, got.Body.String())
	}
}

// A credential that will not resolve is found out before anything is sent.
func TestACredentialThatWillNotResolveRefusesBeforeAnythingIsSent(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	f.putController(f.controllerBodyWithCredential("bmc-nowhere"))
	code, attempt := f.fence()
	if attempt.Outcome == domain.FenceProven {
		t.Fatalf("a controller with no credential produced a fence: %d", code)
	}
	if resets := f.fake.sawResets(); len(resets) != 0 {
		t.Fatalf("the controller was asked for %v", resets)
	}
}

// Reading the power state changes nothing and may be done by anybody who can
// read the fleet. It is also the one way a lost answer is settled.
func TestThePowerStateCanBeReadWithoutTouchingAnything(t *testing.T) {
	f := newFenceFixture(t)
	got := f.call(http.MethodPost, "/api/v1/power-controllers/"+f.nodeID+"/check", "")
	if got.Code != http.StatusOK {
		t.Fatalf("check = %d %s", got.Code, got.Body.String())
	}
	var attempt domain.FenceAttempt
	if err := json.Unmarshal(got.Body.Bytes(), &attempt); err != nil {
		t.Fatal(err)
	}
	if attempt.Outcome != domain.FencePoweredOn {
		t.Fatalf("outcome = %s, want %s", attempt.Outcome, domain.FencePoweredOn)
	}
	if !attempt.Identity.Proven {
		t.Fatalf("identity = %+v", attempt.Identity)
	}
	if resets := f.fake.sawResets(); len(resets) != 0 {
		t.Fatalf("a check asked the controller for %v", resets)
	}
}

// A controller reporting the power already off is sent the cut anyway, and the
// fence then rests on a request that was really made.
//
// This asserted the opposite: that a server the controller called off was sent
// nothing, on the reasoning that a power-off whose answer was lost is settled
// by reading the state rather than by sending it again. That reasoning holds
// for a lost answer, where something was done and only the answer is missing.
// It does not hold here, where nothing was done and the only reason for not
// doing it was the claim under test.
//
// What it cost, measured live: a controller reporting off about a machine that
// was powered on for the whole run produced a proven fence, the standby was
// promoted, and the old primary was never sent anything at all. A ForceOff to
// a machine that is genuinely off changes nothing, which is exactly why
// sending it is the cheap answer; to a machine the controller is lying about,
// it does the one thing a fence is for.
func TestAControllerThatSaysThePowerIsAlreadyOffIsStillSentTheCut(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	f.fake.set(func(fake *redfishFake) { fake.state = "Off" })
	code, attempt := f.fence()
	if code != http.StatusOK {
		t.Fatalf("fence = %d", code)
	}
	// Still a fence: a host that had already gone before the run started is
	// the common disaster, and it must not need two people to settle.
	if attempt.Outcome != domain.FenceProven {
		t.Fatalf("outcome = %s\nproven %v\nunproven %v", attempt.Outcome, attempt.Proven, attempt.Unproven)
	}
	resets := f.fake.sawResets()
	if len(resets) != 1 || resets[0] != "ForceOff" {
		t.Fatalf("the controller was asked for %v, want one ForceOff: a fence that sends nothing is not a fence", resets)
	}
	if mentionsAny(attempt.Proven, "nothing was sent") {
		t.Fatalf("proven = %v; it counts a request nobody sent", attempt.Proven)
	}
}

// Switching a server back on is a different decision from cutting its power,
// so it is a different grant. Somebody who may fence may not un-fence.
func TestSwitchingOnIsASeparateGrantFromFencing(t *testing.T) {
	f := newFenceFixture(t)
	f.memory.PutUser(domain.User{ID: "kim", Username: "kim", Status: "active"})
	grant(f.t, f.server, "kim", "power-fencing", "fence")
	if got := f.as("kim", http.MethodPost, "/api/v1/power-controllers/"+f.nodeID+"/power-on", `{"reason":"failback"}`); got.Code != http.StatusForbidden {
		t.Fatalf("someone with only the fence grant switched a server on: %d %s", got.Code, got.Body.String())
	}
	got := f.call(http.MethodPost, "/api/v1/power-controllers/"+f.nodeID+"/power-on", `{"reason":"failback after the primary came back"}`)
	if got.Code != http.StatusOK {
		t.Fatalf("power on = %d %s", got.Code, got.Body.String())
	}
	if resets := f.fake.sawResets(); len(resets) != 1 || resets[0] != "On" {
		t.Fatalf("the controller was asked for %v, want one On", resets)
	}
}

// Changing a controller is a different grant from editing the fleet, and
// reading one never shows a secret.
func TestRecordingAControllerNeedsItsOwnGrantAndNeverShowsASecret(t *testing.T) {
	f := newFenceFixture(t)
	f.memory.PutUser(domain.User{ID: "kim", Username: "kim", Status: "active"})
	grant(f.t, f.server, "kim", "power-fencing", "read")
	if got := f.as("kim", http.MethodPut, "/api/v1/power-controllers/"+f.nodeID, f.controllerBody("")); got.Code != http.StatusForbidden {
		t.Fatalf("a reader recorded a controller: %d %s", got.Code, got.Body.String())
	}
	got := f.as("kim", http.MethodGet, "/api/v1/power-controllers/"+f.nodeID, "")
	if got.Code != http.StatusOK {
		t.Fatalf("read controller = %d %s", got.Code, got.Body.String())
	}
	if body := got.Body.String(); strings.Contains(body, controllerPassword) {
		t.Fatalf("the controller record carries the password: %s", body)
	}
	if !strings.Contains(got.Body.String(), `"credentialRef":"bmc-seoul"`) {
		t.Fatalf("the controller record does not name its credential: %s", got.Body.String())
	}
}

// An address that would reach this server, its own link or a cloud metadata
// service is refused when the controller is recorded, not when it is used.
func TestAControllerAddressIsHeldToTheAddressRules(t *testing.T) {
	f := newFenceFixture(t)
	// Loopback is not in this list: the fakes these tests start are on
	// loopback and the fixture's guard reaches them. That the real rules
	// refuse loopback is TestNoSettingCanAllowLoopback's job.
	for _, address := range []string{"169.254.169.254", "100.100.100.200", "0.0.0.0", "224.0.0.1", "https://192.0.2.10", "192.0.2.10/redfish", "192.0.2.10:0", "192.0.2.10:70000", "", "192.0.2.10 "} {
		body := fmt.Sprintf(`{"kind":"redfish","address":%q,"verify":"pin","pin":"sha256:%s","credentialRef":"bmc-seoul"}`, address, strings.Repeat("ab", 32))
		got := f.call(http.MethodPut, "/api/v1/power-controllers/"+f.nodeID, body)
		if got.Code < 400 {
			t.Errorf("%q was recorded as a controller address: %d", address, got.Code)
		}
	}
}

// There is no way to record a controller whose certificate is not checked.
func TestAControllerCannotBeRecordedWithoutAWayToCheckItsCertificate(t *testing.T) {
	f := newFenceFixture(t)
	for _, verify := range []string{`"verify":"none"`, `"verify":""`, `"verify":"ca"`, `"verify":"pin"`, `"verify":"skip"`, `"verify":"insecure"`} {
		body := fmt.Sprintf(`{"kind":"redfish","address":"192.0.2.10:443",%s,"credentialRef":"bmc-seoul"}`, verify)
		if got := f.call(http.MethodPut, "/api/v1/power-controllers/"+f.nodeID, body); got.Code < 400 {
			t.Errorf("a controller with %s was recorded: %d %s", verify, got.Code, got.Body.String())
		}
	}
}

// Everything a fence produces, rendered, with the password grepped for: the
// answer, the stored record, the audit log and the attempt history.
func TestNothingAFenceProducesCarriesTheControllerPassword(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	code, _ := f.fence()
	if code != http.StatusOK {
		t.Fatalf("fence = %d", code)
	}
	rendered := []string{
		f.call(http.MethodPost, "/api/v1/power-controllers/"+f.nodeID+"/fence", `{"reason":"again"}`).Body.String(),
		f.call(http.MethodGet, "/api/v1/power-controllers/"+f.nodeID, "").Body.String(),
		f.call(http.MethodGet, "/api/v1/power-controllers", "").Body.String(),
		f.call(http.MethodGet, "/api/v1/power-controllers/"+f.nodeID+"/attempts", "").Body.String(),
		f.call(http.MethodGet, "/api/v1/audit-events?limit=200", "").Body.String(),
		plainJSON(f.memory.ListPowerControllers()),
		plainJSON(f.attempts()),
	}
	for index, body := range rendered {
		if strings.Contains(body, controllerPassword) {
			t.Fatalf("output %d carries the controller password: %s", index, body)
		}
		if strings.Contains(body, "kloudview-fence") {
			t.Fatalf("output %d carries the controller username: %s", index, body)
		}
	}
}

// Every fence is audited, with who asked, what was decided and why, because a
// bank is examined on exactly this.
func TestEveryFenceIsAudited(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	if code, _ := f.fence(); code != http.StatusOK {
		t.Fatalf("fence = %d", code)
	}
	body := f.call(http.MethodGet, "/api/v1/audit-events?limit=200", "").Body.String()
	if !strings.Contains(body, "power-fencing") {
		t.Fatalf("no fence in the audit log: %s", body)
	}
	if !strings.Contains(body, domain.FenceProven) {
		t.Fatalf("the audit log does not say what was decided: %s", body)
	}
}

func mentionsAny(lines []string, phrase string) bool {
	for _, line := range lines {
		if strings.Contains(line, phrase) {
			return true
		}
	}
	return false
}

func (f *fenceFixture) controllerBodyWithCredential(ref string) string {
	address := strings.TrimPrefix(f.fake.URL, "https://")
	return fmt.Sprintf(`{"kind":"redfish","address":%q,"verify":"ca","caRef":"bmc-seoul-ca","serverName":"bmc.example.invalid","credentialRef":%q}`, address, ref)
}

// grant gives one subject one permission over the whole fleet, so a test can
// show that two actions are two grants.
func grant(t *testing.T, server *Server, subject, resource, action string) {
	t.Helper()
	id := "role-" + subject + "-" + resource + "-" + action
	role := server.access.PutRole(access.Role{ID: id, Name: id, Permissions: []access.Permission{
		{Resource: resource, Action: action}, {Resource: "resources", Action: "read"},
	}})
	server.access.PutBinding(access.Binding{ID: "binding-" + id, SubjectID: subject, RoleID: role.ID, ScopeID: "scope-global"})
}

// An address with a colon in it, written every way an operator might write one.
// A bracketed address that kept its brackets produced a host no dial and no
// certificate check could ever match, and nothing noticed until the moment the
// power was wanted.
func TestAnAddressWithAColonInItIsReadTheWayAnOperatorWroteIt(t *testing.T) {
	for _, row := range []struct{ address, host, port string }{
		{"192.0.2.10", "192.0.2.10", "443"},
		{"192.0.2.10:8443", "192.0.2.10", "8443"},
		{"bmc.example.com", "bmc.example.com", "443"},
		{"bmc.example.com:8443", "bmc.example.com", "8443"},
		{"[2001:db8::1]", "2001:db8::1", "443"},
		{"[2001:db8::1]:8443", "2001:db8::1", "8443"},
		{"2001:db8::1", "2001:db8::1", "443"},
	} {
		host, port, err := splitControllerAddress(row.address)
		if err != nil {
			t.Errorf("%q was refused: %v", row.address, err)
			continue
		}
		if host != row.host || port != row.port {
			t.Errorf("%q read as host %q port %q, want %q and %q", row.address, host, port, row.host, row.port)
		}
	}
	// And the ways nobody can act on.
	for _, address := range []string{"[2001:db8::1", "2001:db8::1]", "[]", "[2001:db8::1]:", "192.0.2.10:", ":443"} {
		if host, port, err := splitControllerAddress(address); err == nil {
			t.Errorf("%q was accepted as host %q port %q", address, host, port)
		}
	}
}

// Switching a server back on takes its second reading on a deadline of its own.
// A server that did start, reported as unknown because the first exchange had
// spent the whole limit, is a failback somebody repeats.
func TestTheSecondReadingOfAFailbackHasATimeLimitOfItsOwn(t *testing.T) {
	f := newFenceFixture(t)
	// A controller that answers promptly, and a wait before the second reading
	// that is longer than one exchange is allowed to take. Nothing here is
	// slow: what used to fail is only that the second reading was taken
	// through the first request's deadline, which the wait had outlived.
	f.server.fenceTimeout = 300 * time.Millisecond
	f.server.fenceSettle = 450 * time.Millisecond

	got := f.call(http.MethodPost, "/api/v1/power-controllers/"+f.nodeID+"/power-on", `{"reason":"failback after the primary came back"}`)
	if got.Code != http.StatusOK {
		t.Fatalf("power on = %d %s", got.Code, got.Body.String())
	}
	var attempt domain.FenceAttempt
	if err := json.Unmarshal(got.Body.Bytes(), &attempt); err != nil {
		t.Fatal(err)
	}
	if attempt.Outcome != domain.FencePoweredOn {
		t.Fatalf("outcome = %s, want %s; the second reading ran on a limit the first had already spent\nproven %v\nunproven %v",
			attempt.Outcome, domain.FencePoweredOn, attempt.Proven, attempt.Unproven)
	}
}

// The gap tells an operator to run a check, and before this the check could
// not close it: the reading was thrown away here and the plan looked for a
// stored reading, so controller-unproven stood for ever on a controller that
// had been checked and had answered. Found by checking one and watching the
// warning stay exactly where it was.
func TestAControllerAnswersForItselfOnceAndIsThenProven(t *testing.T) {
	f := newFenceFixture(t)
	if standing := f.server.controllerStanding(context.Background(), f.nodeID); standing.Proven {
		t.Fatal("a controller nobody has checked reads as proven")
	}
	if got := f.call(http.MethodPost, "/api/v1/power-controllers/"+f.nodeID+"/check", ""); got.Code != http.StatusOK {
		t.Fatalf("check = %d %s", got.Code, got.Body.String())
	}
	standing := f.server.controllerStanding(context.Background(), f.nodeID)
	if !standing.Proven {
		t.Fatalf("the controller answered and proved it belongs to this node, and it still reads unproven: %+v", standing)
	}
	if standing.Reason != "" {
		t.Errorf("a proven controller carries a reason: %q", standing.Reason)
	}
}

// And readings do not bury the attempts that changed something: one reading is
// held per node and a new one replaces it, which is why keeping them is safe.
func TestReadingThePowerManyTimesKeepsOneReadingAndEveryRealAttempt(t *testing.T) {
	f := newFenceFixture(t)
	for range 5 {
		if got := f.call(http.MethodPost, "/api/v1/power-controllers/"+f.nodeID+"/check", ""); got.Code != http.StatusOK {
			t.Fatalf("check = %d %s", got.Code, got.Body.String())
		}
	}
	reads, others := 0, 0
	for _, attempt := range f.attempts() {
		if attempt.Action == domain.PowerActionRead {
			reads++
		} else {
			others++
		}
	}
	if reads != 1 {
		t.Errorf("five checks left %d readings; one is held per node", reads)
	}
	if others != 0 {
		t.Errorf("a check left %d attempts that were not readings", others)
	}
}

// The lie. A controller that reports the power off about a machine that is
// running, and keeps reporting it, must not produce a proven fence without the
// cut ever being sent -- which is what it used to do.
//
// Measured live, with a controller reporting Off while its machine was powered
// on for the whole run: the fence read proven, the standby was promoted, and
// nothing was sent to the old primary at any point in the procedure. All four
// legs of the proof read as satisfied while two were degenerate: a request
// never made, and a reading taken before it standing in for one after it. The
// run only avoided a second writer because the lab had killed that host's
// database itself, for unrelated reasons.
//
// It took two faults at once, and the write-up says so: the silence leg is a
// hard conjunct, so a host that is alive and still reporting contradicts the
// controller and no fence follows. What got through was a controller
// misreporting off AND an independent cause of silence -- a stopped agent, in
// the measured case. This fixture manufactures the silence the same way.
//
// **This still ends in a proven fence, and that is the honest answer.** A
// controller that accepts the cut and reports off twice afterwards has said
// everything a controller can say, and nothing in this product sees past it:
// there is no reading of the machine itself anywhere in a fence. What changed
// is that the product now acts before believing. The claim is no longer its own
// evidence, a real power-off reaches a machine the controller is wrong about,
// and the record rests on a request that was really made.
//
// So this test asserts the limit as well as the fix. A controller that lies and
// ignores what it is told still produces a proof, docs/dr-failover.md says so
// in those words, and closing it needs a reading from outside the controller --
// which this product does not have and which is written up as the change to
// make next.
func TestAControllerLyingAboutARunningMachineIsSentTheCutBeforeItIsBelieved(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	// Reports Off throughout, and ignores anything it is asked to do: the
	// machine behind it never changes state. This is the lie.
	f.fake.set(func(fake *redfishFake) {
		fake.state = "Off"
		fake.acceptAndDoNothing = true
	})
	code, attempt := f.fence()
	if code != http.StatusOK {
		t.Fatalf("fence = %d", code)
	}
	// The cut was sent. That is the whole of what this product can do about a
	// controller it cannot verify, and it used to do nothing.
	resets := f.fake.sawResets()
	if len(resets) != 1 || resets[0] != "ForceOff" {
		t.Fatalf("the controller was asked for %v; a fence that sends nothing is not a fence", resets)
	}
	// And no line of the record claims a request nobody made or a reading from
	// before one.
	for _, line := range attempt.Proven {
		if strings.Contains(line, "nothing was sent") {
			t.Errorf("the record counts a request nobody sent: %q", line)
		}
	}
	// The limit, asserted so that nobody reads the fix as more than it is.
	if attempt.Outcome != domain.FenceProven {
		t.Fatalf("outcome = %s. This is expected to stay proven: a controller that accepts the cut and reports off "+
			"twice has said all a controller can say, and a fence reads nothing but the controller. If this now "+
			"refuses, something reads the machine itself and this comment and the docs are out of date",
			attempt.Outcome)
	}
}

// The other lie. A controller that really carries out the power-off and
// misreports the state afterwards: its words are false and its action was real.
//
// This is the shape the lab's own fake takes, and it is only reachable at all
// because the cut is now sent. Before, a controller reporting Off beforehand
// short-circuited the whole thing and the state was never read again. Now the
// cut goes out, the machine really goes off, the controller reports it on, and
// the fence is refused on its own readings -- which is the right answer: a
// product that cannot verify its controller must not promote on its word, and
// two people are how this one is settled.
func TestAControllerThatCutsThePowerAndThenMisreportsItIsNotAFence(t *testing.T) {
	f := newFenceFixture(t)
	f.silent(2 * time.Minute)
	f.fake.set(func(fake *redfishFake) {
		fake.state = "Off"
		fake.reportsAfterOff = "On"
	})
	code, attempt := f.fence()
	if code != http.StatusOK {
		t.Fatalf("fence = %d", code)
	}
	if attempt.Outcome == domain.FenceProven {
		t.Fatalf("a controller that reports the server on after the cut proved a fence: %v", attempt.Proven)
	}
	if resets := f.fake.sawResets(); len(resets) != 1 || resets[0] != "ForceOff" {
		t.Fatalf("the controller was asked for %v, want one ForceOff", resets)
	}
	if !mentionsAny(attempt.Unproven, "reports the server is On") {
		t.Fatalf("unproven = %v; it does not say what the readings said", attempt.Unproven)
	}
	// And it does not say the machine is running. In this very shape the cut
	// was carried out and the host really is off: only the controller's report
	// is wrong, and a fence reads nothing but the controller.
	if mentionsAny(attempt.Unproven, "the server is running") {
		t.Fatalf("unproven = %v; it states a condition of the machine", attempt.Unproven)
	}
}
