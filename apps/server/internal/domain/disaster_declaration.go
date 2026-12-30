package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Declaring a disaster.
//
// KloudView does not decide that a disaster has happened. A person on this
// group's own list decides, writes down what they saw and why, and a second
// person approves. Only then is there anything to run.
//
// Four things make this more than a button:
//
//   - The declarer has to be on the group's list and still working here at the
//     moment they declare, checked with the same mayDeclare the group's own
//     routes use.
//   - A second person approves, and it may not be the declarer.
//   - It expires. A declaration made at two in the morning and approved at six
//     is approved against evidence nobody has looked at.
//   - It can be withdrawn, until the first change is made to a host. After
//     that there is nothing to withdraw: the change is on the host and the way
//     back is a procedure of its own.
//
// A drill goes through all of it and is marked as one on every screen, every
// message and every record. The one thing a drill must never be is mistaken
// for the real thing, and the one thing a real one must never be is mistaken
// for a drill, so the mark is on the declaration, on the run, and on every
// record either of them writes -- never worked out by a reader.

// DeclarationEvent is what is being declared. The list is closed: each one
// means something different for what a failover does, and a free-text event
// would be a field nothing reads.
const (
	// EventServerLost is the server that runs this group being gone or
	// unreachable, with its site otherwise working.
	EventServerLost = "server-lost"
	// EventSiteLost is the whole primary site being gone. Its controllers are
	// in it, so a proven power fence is usually not available and two people's
	// word is the way the fence is settled.
	EventSiteLost = "site-lost"
	// EventPlannedSwitch is no disaster at all: a switch made on purpose, with
	// a clean stop first and no loss as a condition of going on.
	EventPlannedSwitch = "planned-switch"
	// EventComeHome is going back to the side the group came from, after it
	// has been rebuilt by hand as a standby of the side that took over. It is
	// the only event that authorises a failback, and a failback is the only
	// thing it authorises.
	//
	// It is a declaration of its own rather than part of the failover that
	// went out, because by now the world is not what the first approver read:
	// the sides have swapped, the data to be careful of is the data written
	// since the switch, and the host to be stopped is the one currently
	// serving customers. That is a fresh plan, a fresh loss figure, and two
	// people who have read them.
	EventComeHome = "come-home"
)

// DeclarationEvents are every event a declaration may name, in the order a
// console offers them.
func DeclarationEvents() []string {
	return []string{EventServerLost, EventSiteLost, EventPlannedSwitch, EventComeHome}
}

// DeclarationEventAllowed reports whether an event is one of them.
func DeclarationEventAllowed(event string) bool {
	for _, allowed := range DeclarationEvents() {
		if event == allowed {
			return true
		}
	}
	return false
}

// Declaration statuses.
const (
	// DeclarationDeclared is one person having declared it. Nothing runs.
	DeclarationDeclared = "declared"
	// DeclarationApproved is a second person having approved it. The failover
	// may be started, until it expires.
	DeclarationApproved = "approved"
	// DeclarationStarted is the failover run having been created from it. A
	// declaration authorises one run and no more.
	DeclarationStarted = "started"
	// DeclarationWithdrawn is somebody having taken it back before any host
	// was touched.
	DeclarationWithdrawn = "withdrawn"
	// DeclarationExpired is nobody having approved it, or nobody having
	// started it, in time.
	DeclarationExpired = "expired"
	// DeclarationSpent is the run it authorised having finished, whatever the
	// run's own outcome. The declaration is part of the record from here and
	// authorises nothing further.
	DeclarationSpent = "spent"
)

// How long a declaration stands.
const (
	// DeclarationApprovalValidity is how long a declaration waits for its
	// second person. It is the same half hour two people's word at a rack is
	// good for, because it is the same kind of statement: somebody looked at
	// something, and an hour later they are standing behind a reading rather
	// than a sighting.
	DeclarationApprovalValidity = 30 * time.Minute
	// DeclarationStartValidity is how long an approved declaration may wait
	// before the failover is started. It is shorter than the approval window
	// because the evidence is a quarter of an hour old by then and the
	// approver read it when it was new.
	DeclarationStartValidity = 15 * time.Minute
)

// DeclarationFact is one fact a declaration rests on, in one word.
//
// A word and not a number, deliberately. A figure that moves every second --
// how many bytes are waiting, how many milliseconds since the last message --
// cannot be compared between the moment somebody approved and the moment the
// run starts, and no decision turns on its exact value. What a decision turns
// on is whether the standby is connected, whether the old primary is still
// reporting, whether the service is up. Those are words, and a word that
// changed is a decision to make again.
type DeclarationFact struct {
	// Subject is the node, or the node and the source, this is about.
	Subject string `json:"subject"`
	// Name is which fact. See the DeclarationFact names below.
	Name string `json:"name"`
	// State is the fact itself, in one word, "unknown" included.
	State string `json:"state"`
	// Detail is what it was read from, for whoever reads the record. It is not
	// part of the fingerprint: it carries figures and times, which move.
	Detail string `json:"detail,omitempty"`
}

// Fact names. Each is one question a failover's safety turns on.
const (
	// FactAgentReporting is whether the node's agent is still being heard. A
	// silent agent says only that nothing is arriving; it never says the
	// server is off.
	FactAgentReporting = "agent-reporting"
	// FactMemberService is whether a member service is running, as the node
	// last reported it.
	FactMemberService = "member-service"
	// FactUpstreamConnected is whether a standby is connected to its primary.
	FactUpstreamConnected = "upstream-connected"
	// FactClusterRole is whether a declared cluster says it is a primary or a
	// standby. A standby that has become a primary since somebody approved is
	// the one change that must stop a failover dead.
	FactClusterRole = "cluster-role"
	// FactWithinRPO is whether the recovery point this product can place is
	// inside the group's own objective.
	FactWithinRPO = "within-rpo"
)

// DeclarationEvidence is the facts a declaration was made on, and their digest.
type DeclarationEvidence struct {
	ObservedAt time.Time         `json:"observedAt"`
	Facts      []DeclarationFact `json:"facts"`
	// Fingerprint is the digest of every fact's subject, name and state, in a
	// fixed order. Two evidences with one digest say the same thing.
	Fingerprint string `json:"fingerprint"`
}

// Fingerprint is the digest of these facts. It is computed rather than stored,
// so a record whose facts were edited cannot carry a digest that says they
// were not.
func (e DeclarationEvidence) Fingerprint16() string {
	lines := make([]string, 0, len(e.Facts))
	for _, fact := range e.Facts {
		lines = append(lines, fact.Subject+"|"+fact.Name+"|"+fact.State)
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])[:16]
}

// EvidenceChange is one fact that is not what it was.
type EvidenceChange struct {
	Subject string `json:"subject"`
	Name    string `json:"name"`
	Was     string `json:"was"`
	Now     string `json:"now"`
}

// Words is the change as a sentence, for a refusal and for a record.
func (c EvidenceChange) Words() string {
	switch {
	case c.Was == "":
		return fmt.Sprintf("%s: %s is now %s, and was not being read when this was approved", c.Subject, c.Name, c.Now)
	case c.Now == "":
		return fmt.Sprintf("%s: %s was %s when this was approved, and is not being read now", c.Subject, c.Name, c.Was)
	default:
		return fmt.Sprintf("%s: %s was %s when this was approved and is %s now", c.Subject, c.Name, c.Was, c.Now)
	}
}

// EvidenceChanges is every fact that differs between what was approved and
// what is true now, in a fixed order.
func EvidenceChanges(approved, now DeclarationEvidence) []EvidenceChange {
	was := map[string]DeclarationFact{}
	for _, fact := range approved.Facts {
		was[fact.Subject+"|"+fact.Name] = fact
	}
	is := map[string]DeclarationFact{}
	for _, fact := range now.Facts {
		is[fact.Subject+"|"+fact.Name] = fact
	}
	keys := map[string]bool{}
	for key := range was {
		keys[key] = true
	}
	for key := range is {
		keys[key] = true
	}
	ordered := make([]string, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	sort.Strings(ordered)
	changes := []EvidenceChange{}
	for _, key := range ordered {
		before, after := was[key], is[key]
		if before.State == after.State {
			continue
		}
		parts := strings.SplitN(key, "|", 2)
		changes = append(changes, EvidenceChange{Subject: parts[0], Name: parts[1], Was: before.State, Now: after.State})
	}
	return changes
}

// DisasterDeclaration is one person saying a disaster has happened to one
// group, and everything that was true when they said it.
type DisasterDeclaration struct {
	ID        string `json:"id"`
	GroupID   string `json:"groupId"`
	GroupName string `json:"groupName"`
	// Drill marks a practice. It is on the record itself so that no screen,
	// message or export has to resolve anything to say so.
	Drill bool   `json:"drill"`
	Event string `json:"event"`
	// Observed is what the declarer saw, in their own words, and Why is why
	// they call it a disaster. Both are required: a declaration with no account
	// of what was seen is a button press, and an examiner asks for the account.
	Observed string `json:"observed"`
	Why      string `json:"why"`
	// Evidence is what this server could read at the moment of the
	// declaration, and Loss how much recent data may be lost by it.
	Evidence DeclarationEvidence `json:"evidence"`
	Loss     ExpectedLoss        `json:"loss"`
	// FenceRequired is every node that could still be writing this group's
	// data, pinned here. The run this declaration authorises carries the same
	// list, and nothing in it promotes, adds an address or moves traffic until
	// every one of them is settled.
	FenceRequired []string `json:"fenceRequired"`
	// TargetIDs is every node the failover would act on, both sides.
	TargetIDs []string `json:"targetIds"`

	Status      string     `json:"status"`
	DeclaredBy  string     `json:"declaredBy"`
	DeclaredAt  time.Time  `json:"declaredAt"`
	ExpiresAt   time.Time  `json:"expiresAt"`
	ApprovedBy  string     `json:"approvedBy,omitempty"`
	ApprovedAt  *time.Time `json:"approvedAt,omitempty"`
	ApprovalWhy string     `json:"approvalWhy,omitempty"`

	WithdrawnBy  string     `json:"withdrawnBy,omitempty"`
	WithdrawnAt  *time.Time `json:"withdrawnAt,omitempty"`
	WithdrawnWhy string     `json:"withdrawnWhy,omitempty"`

	// RunID is the failover this declaration authorised, once it was started.
	RunID string `json:"runId,omitempty"`
	// FirstActionAt is when the first change to a host was made under this
	// declaration. From that moment there is nothing to withdraw.
	FirstActionAt *time.Time `json:"firstActionAt,omitempty"`
	UpdatedAt     time.Time  `json:"updatedAt"`
}

// Live reports whether this declaration still stands for something: it has not
// been withdrawn, has not expired, and its run has not finished.
func (d DisasterDeclaration) Live() bool {
	switch d.Status {
	case DeclarationDeclared, DeclarationApproved, DeclarationStarted:
		return true
	}
	return false
}

// Deadline is when this declaration stops standing, by its status. A declared
// one waits for its second person; an approved one waits to be started.
func (d DisasterDeclaration) Deadline() time.Time { return d.ExpiresAt }

// ExpiredAt reports whether this declaration has run out by the given moment.
// A started one never runs out: the run has its own limit, and a declaration
// that expired under a run in flight would leave the run unauthorised half way
// through, which is not a state anybody can act on.
func (d DisasterDeclaration) ExpiredAt(now time.Time) bool {
	switch d.Status {
	case DeclarationDeclared, DeclarationApproved:
		return !now.Before(d.ExpiresAt)
	}
	return false
}

// MayWithdraw is why this declaration cannot be taken back, empty where it can.
//
// Easy to withdraw until the first change is made, and impossible after: a
// declaration somebody made by mistake at three in the morning should cost
// them one request, and one whose fence has already cut a server's power is
// not something a withdrawal puts back.
func (d DisasterDeclaration) MayWithdraw() string {
	if d.FirstActionAt != nil {
		return fmt.Sprintf("this declaration has already changed something on a host, at %s. There is nothing to "+
			"withdraw: read the run's record and decide what to do next, which for a failover that has gone past the "+
			"promote is a failback and not an undo", d.FirstActionAt.UTC().Format(time.RFC3339))
	}
	switch d.Status {
	case DeclarationDeclared, DeclarationApproved:
		return ""
	case DeclarationWithdrawn:
		return fmt.Sprintf("%s withdrew this already", d.WithdrawnBy)
	case DeclarationExpired:
		return "this declaration has run out, so it authorises nothing and there is nothing to withdraw"
	default:
		return fmt.Sprintf("this declaration is %s", d.Status)
	}
}

// MayApprove is why this declaration cannot be approved by this person, empty
// where it can.
//
// The declarer may not approve their own. That is the whole of what a second
// person is for, and a product that let one account do both would be recording
// two signatures from one decision.
func (d DisasterDeclaration) MayApprove(by string, now time.Time) string {
	// Expiry is read first, and by status as well as by the clock. A caller
	// that ages declarations before reading one -- which every route does, so
	// that an expired declaration is never served as live -- arrives here with
	// the status already flipped to expired, and a check that only looked at
	// the clock would fall through to the generic answer below. The person at
	// three in the morning would be told a word and no next step.
	if d.Status == DeclarationExpired || (d.Status == DeclarationDeclared && d.ExpiredAt(now)) {
		return fmt.Sprintf("this declaration is %s: it ran out at %s. Declare it again, so that whoever approves "+
			"is approving against evidence somebody has just read",
			DeclarationExpired, d.ExpiresAt.UTC().Format(time.RFC3339))
	}
	if d.Status != DeclarationDeclared {
		return fmt.Sprintf("this declaration is %s, and only one that is %s is waiting to be approved", d.Status, DeclarationDeclared)
	}
	if strings.EqualFold(strings.TrimSpace(by), strings.TrimSpace(d.DeclaredBy)) {
		return fmt.Sprintf("%s declared this, and the person who declares a disaster cannot also approve it. "+
			"A second person is the whole of what this step is", d.DeclaredBy)
	}
	return ""
}

// MayStart is why the failover this declaration authorises cannot be started,
// empty where it can.
func (d DisasterDeclaration) MayStart(now time.Time) string {
	// Expired first, for the same reason as MayApprove: the route ages it
	// before it reads it, so by the time this runs the clock has already been
	// turned into a status and the words below would never be reached.
	if d.Status == DeclarationExpired {
		ranOut := d.ExpiresAt.UTC().Format(time.RFC3339)
		if d.ApprovedAt != nil {
			return fmt.Sprintf("this declaration is %s: it was approved at %s and ran out at %s before anybody "+
				"started it. Declare it again rather than starting on evidence nobody has looked at since",
				DeclarationExpired, d.ApprovedAt.UTC().Format(time.RFC3339), ranOut)
		}
		return fmt.Sprintf("this declaration is %s: it ran out at %s before a second person approved it. Declare "+
			"it again rather than starting on evidence nobody has looked at since", DeclarationExpired, ranOut)
	}
	switch d.Status {
	case DeclarationApproved:
	case DeclarationDeclared:
		return "nobody has approved this declaration yet. A failover takes one declaration and one approval, " +
			"and they are two people"
	case DeclarationStarted:
		return fmt.Sprintf("this declaration already started %s. One declaration authorises one run", d.RunID)
	case DeclarationSpent:
		// Reachable only since a finished run began spending its declaration,
		// so these are the first words anybody reads here. They have to say
		// what to do, because the thing to do is not obvious: the run is over,
		// the group may well need another move, and the answer is a new
		// declaration and a new second person rather than anything done to
		// this one.
		return fmt.Sprintf("this declaration was spent on %s, which has finished. One declaration authorises "+
			"one run, so whatever is needed now is a fresh declaration that two people have been through -- "+
			"including going back, which is declared as %s", d.RunID, EventComeHome)
	default:
		return fmt.Sprintf("this declaration is %s", d.Status)
	}
	if d.ExpiredAt(now) {
		return fmt.Sprintf("this declaration was approved at %s and ran out at %s before anybody started it. "+
			"Declare it again rather than starting on evidence nobody has looked at since",
			d.ApprovedAt.UTC().Format(time.RFC3339), d.ExpiresAt.UTC().Format(time.RFC3339))
	}
	return ""
}

// DrillWords is what every screen, message and record says about a drill or a
// real declaration. It is one function so that no two of them can say it
// differently, which is the only way a drill is never mistaken for the real
// thing and the real thing is never mistaken for a drill.
func DrillWords(drill bool) string {
	if drill {
		return "DRILL"
	}
	return "REAL"
}

// PlanNotDeclaredWords is what a plan read against no declaration says, in
// place of either answer.
const PlanNotDeclaredWords = "NOT DECLARED"

// PlanMarkWords is the word a plan carries. It is the same decision DrillWords
// makes with one more answer, because a plan is the one surface that exists
// before anybody has declared anything: a declaration, a run and a record all
// have a declaration behind them by construction, and a plan does not.
//
// Saying REAL there asserted something nobody had said yet, and it could end
// up on the page that matters most. Marking a drill changes neither the
// procedure nor its fingerprint, so a by-hand copy printed before declaring is
// still a valid copy of the procedure afterwards -- which is how somebody
// could carry a sheet headed REAL through a drill that every screen was
// calling DRILL. That is the one thing a single word decided in a single
// function exists to prevent.
func PlanMarkWords(declared, drill bool) string {
	if !declared {
		return PlanNotDeclaredWords
	}
	return DrillWords(drill)
}

// DeclarationLimits are the lengths this server stores.
const (
	DeclarationObservedLimit = 2000
	DeclarationWhyLimit      = 2000
)

// CheckDeclaration refuses a declaration this server would not store. It is
// everything that can be said about one without reading a group, a person or a
// report, so the same check runs for the API and for a test.
func CheckDeclaration(declaration DisasterDeclaration) error {
	if !DeclarationEventAllowed(declaration.Event) {
		return fmt.Errorf("the event is one of %v", DeclarationEvents())
	}
	if strings.TrimSpace(declaration.Observed) == "" {
		return fmt.Errorf("say what you saw: a declaration with no account of what was observed is a button press, " +
			"and it is the first thing an examiner asks for")
	}
	if strings.TrimSpace(declaration.Why) == "" {
		return fmt.Errorf("say why this is a disaster for this group")
	}
	if len(declaration.Observed) > DeclarationObservedLimit {
		return fmt.Errorf("what was observed is longer than %d characters", DeclarationObservedLimit)
	}
	if len(declaration.Why) > DeclarationWhyLimit {
		return fmt.Errorf("why is longer than %d characters", DeclarationWhyLimit)
	}
	return nil
}

// What the second person is told before they approve.
//
// A declaration is one person saying a disaster has happened and a second
// person agreeing. The second person is agreeing to consequences, and this is
// the list of them in plain words, decided in one place so that no screen,
// message or API answer can leave one out or soften one.
//
// A DRILL carries two more than a real declaration, and they are the two that
// make people hesitate -- which is the point of putting them here:
//
//  1. The interruption is real. A drill of a failover is a failover. The
//     service stops, on production hosts, in front of whoever is using it, for
//     as long as the switch takes. A product that let somebody approve a drill
//     thinking it was a simulation would be lying by omission.
//
//  2. What is written at the recovery site has to come back. A drill is a
//     switch AND back, and the way back is not a rewind: the old side has to
//     be rebuilt as a standby from the side that took over -- work a DBA does
//     by hand -- before any failback can run. Until that is done and the
//     failback has finished, every write this drill accepts exists only at the
//     recovery site, and nothing else in this product will bring it home.

// DeclarationConsequences is what approving this declaration means, in order.
func DeclarationConsequences(d DisasterDeclaration, memberCount int) []string {
	lines := []string{}
	if d.Drill {
		lines = append(lines,
			"This is a drill, and the interruption is real. A drill of a failover IS a failover: the service of "+
				d.GroupName+" stops on the side it runs on now, on the hosts it really runs on, in front of whoever "+
				"is using it, for as long as the switch takes. Nothing here is simulated.")
	}
	lines = append(lines, fmt.Sprintf(
		"The service is interrupted. %s of %s %s stopped on the side running them now before anything starts on the other side.",
		plural(memberCount, "service"), d.GroupName, isAre(memberCount)))
	if len(d.FenceRequired) > 0 {
		lines = append(lines, fmt.Sprintf(
			"%s %s stopped from writing, and %s stopped: %s. Where the power cannot be cut and reported off by its controller, two "+
				"people have to put their own names to each one being off, and that is a thing they are answerable for.",
			plural(len(d.FenceRequired), "server"), isAre(len(d.FenceRequired)),
			stayStays(len(d.FenceRequired)), englishList(d.FenceRequired)))
	}
	if d.Loss.Summary != "" {
		lines = append(lines, "Whatever the side that stops had and the side that takes over has not is lost: "+
			d.Loss.Summary+".")
	}
	if d.Drill {
		lines = append(lines,
			"Data written at the recovery site during this drill has to be brought back, and nothing in this product "+
				"brings it back by itself. The way home is a second run, and nobody can start it until somebody "+
				"rebuilds the old side as a standby from the side that took over, by hand. Until that is done and the "+
				"failback has finished, every write this drill accepts exists only at the recovery site.")
	}
	return lines
}

// DeclarationConsequencesKorean is the same list, in Korean, line for line. The
// two are written side by side and tested to be the same length, because an
// approver reading Korean must be told the same things in the same order.
func DeclarationConsequencesKorean(d DisasterDeclaration, memberCount int) []string {
	lines := []string{}
	if d.Drill {
		lines = append(lines,
			"이것은 훈련이고, 서비스 중단은 실제입니다. 페일오버 훈련은 곧 페일오버입니다. "+d.GroupName+
				"의 서비스는 지금 돌고 있는 쪽에서, 실제 운영 호스트에서, 쓰고 있는 사람들 앞에서, 전환이 끝날 때까지 멈춥니다. "+
				"여기에 모의로 하는 것은 하나도 없습니다.")
	}
	lines = append(lines, fmt.Sprintf(
		"서비스가 중단됩니다. %s의 서비스 %d개는 반대쪽에서 무엇이 시작되기 전에 지금 돌고 있는 쪽에서 먼저 멈춥니다.",
		d.GroupName, memberCount))
	if len(d.FenceRequired) > 0 {
		lines = append(lines, fmt.Sprintf(
			"서버 %d대가 쓰기를 멈추고, 멈춘 채로 있습니다: %s. 전원을 끊고 꺼진 것을 되읽을 수 없는 경우에는 두 사람이 "+
				"각자 자기 이름을 걸고 그 서버가 꺼졌다고 확인해야 하며, 그것은 그 두 사람이 책임지는 일입니다.",
			len(d.FenceRequired), strings.Join(d.FenceRequired, ", ")))
	}
	if d.Loss.Summary != "" {
		// Not d.Loss.Summary: that is the English sentence, and putting it
		// here gave a Korean reader the frame of the most important sentence
		// in this product in their language and its content -- what will
		// actually be lost -- in English.
		lines = append(lines, "멈추는 쪽에 있었고 넘겨받는 쪽에 없는 것은 잃습니다: "+LossSummaryKorean(d.Loss)+".")
	}
	if d.Drill {
		lines = append(lines,
			"이 훈련 중에 재해복구센터 쪽에서 쓴 데이터는 반드시 되가져와야 하며, 이 제품이 저절로 되가져오지 않습니다. "+
				"돌아오는 길은 별도의 실행이고, 누군가 넘겨받은 쪽을 기준으로 옛 쪽을 대기 서버로 손수 다시 만들기 전에는 "+
				"아무도 그것을 시작할 수 없습니다. 그 일이 끝나고 페일백이 완료되기 전까지, 이 훈련이 받아들인 모든 쓰기는 "+
				"재해복구센터에만 있습니다.")
	}
	return lines
}

// isAre agrees the verb with the count.
func isAre(count int) string {
	if count == 1 {
		return "is"
	}
	return "are"
}

// stayStays agrees the second verb of the same sentence with the count. One
// server read "1 server is stopped from writing, and stay stopped", in a
// document a regulator reads.
func stayStays(count int) string {
	if count == 1 {
		return "stays"
	}
	return "stay"
}
