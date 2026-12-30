package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// judge runs one pass of the evaluation job, as the server does every minute.
func (f *protectionFixture) judge() {
	f.t.Helper()
	f.server.evaluateReadinessOnce(context.Background(), time.Now().UTC())
}

// readinessAs is the DR readiness page as one person sees it.
func (f *protectionFixture) readinessAs(subject string) []groupReadinessBody {
	f.t.Helper()
	got := f.as(subject, http.MethodGet, "/api/v1/dr-readiness", "")
	if got.Code != http.StatusOK {
		f.t.Fatalf("dr-readiness as %s = %d %s", subject, got.Code, got.Body.String())
	}
	var body struct {
		Items []groupReadinessBody `json:"items"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		f.t.Fatalf("%v in %s", err, got.Body.String())
	}
	return body.Items
}

func (f *protectionFixture) readinessBodyAs(subject string) string {
	f.t.Helper()
	return f.as(subject, http.MethodGet, "/api/v1/dr-readiness", "").Body.String()
}

func findingCodes(group groupReadinessBody) []string {
	codes := []string{}
	for _, event := range group.Events {
		for _, item := range event.Items {
			for _, finding := range item.Findings {
				codes = append(codes, finding.Code)
			}
		}
	}
	return codes
}

// A reader who may see part of a group is shown the group's real verdict. The
// alternative -- the verdict of the part they happen to be allowed to see --
// would read as "needs work" on a group that cannot be recovered at all, which
// is the false ready this product exists to prevent.
func TestAScopedReaderSeesTheRealVerdictAndNothingAboutAHiddenNode(t *testing.T) {
	f := newProtectionFixture(t)
	f.scopedTo()
	group := f.create(f.coreGroup())
	f.judge()

	whole := f.readinessAs("admin")
	part := f.readinessAs("kim")
	if len(whole) != 1 || len(part) != 1 {
		t.Fatalf("admin sees %d groups and kim %d, want one each", len(whole), len(part))
	}
	if part[0].Verdict != whole[0].Verdict {
		t.Fatalf("kim is shown %s where the group is %s", part[0].Verdict, whole[0].Verdict)
	}
	for index, event := range whole[0].Events {
		if part[0].Events[index].Verdict != event.Verdict {
			t.Fatalf("kim is shown %s on %s where the group is %s", part[0].Events[index].Verdict, event.Event, event.Verdict)
		}
		for position, item := range event.Items {
			if part[0].Events[index].Items[position].Verdict != item.Verdict {
				t.Fatalf("kim is shown %s on %s/%s where the group is %s",
					part[0].Events[index].Items[position].Verdict, event.Event, item.Item, item.Verdict)
			}
		}
	}
	if part[0].FullyVisible || part[0].HiddenFindings == 0 {
		t.Fatalf("kim is told the verdict is whole: fullyVisible=%v hidden=%d", part[0].FullyVisible, part[0].HiddenFindings)
	}
	if whole[0].HiddenFindings != 0 || !whole[0].FullyVisible {
		t.Fatalf("admin is told part of the group is hidden: %+v", whole[0])
	}
	// Part of the reason, not none of it: the filter is per finding and not
	// all or nothing, or a scoped reader would be shown a verdict with nothing
	// behind it.
	if len(findingCodes(part[0])) == 0 {
		t.Fatalf("kim sees no findings at all, want the ones about her own node")
	}
	if len(findingCodes(part[0])) >= len(findingCodes(whole[0])) {
		t.Fatalf("kim sees %d findings of the group's %d", len(findingCodes(part[0])), len(findingCodes(whole[0])))
	}
	// And nothing about the node she may not see reaches her: not its id, not
	// its name, in any field of the whole body.
	body := f.readinessBodyAs("kim")
	for _, hidden := range []string{f.nodeB, "node-02", "redis", "/srv/redis", "nightly"} {
		if strings.Contains(body, hidden) {
			t.Fatalf("kim's DR readiness names %q, which is outside her scope: %s", hidden, body)
		}
	}
	if !strings.Contains(body, f.nodeA) {
		t.Fatalf("kim's DR readiness names nothing about her own node: %s", body)
	}
	// The group itself is still named, because the group is hers to read.
	if part[0].GroupID != group.ID || part[0].GroupName != "Core banking" {
		t.Fatalf("kim is shown %+v, want the group she may read", part[0])
	}
}

// A group the job has not reached is not a group with nothing wrong.
func TestAGroupTheJobHasNotReachedIsNeverShownAsReady(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(f.coreGroup())

	items := f.readinessAs("admin")
	if len(items) != 1 {
		t.Fatalf("the page shows %d groups, want the one that exists", len(items))
	}
	if items[0].Status != store.ReadinessAwaitingEvaluation {
		t.Fatalf("an unjudged group reads status %q", items[0].Status)
	}
	if items[0].Verdict != domain.ReadinessUnknown {
		t.Fatalf("an unjudged group reads %q, want unknown: no client may show it as ready", items[0].Verdict)
	}
	if items[0].EvaluatedAt != nil || items[0].Since != nil {
		t.Fatalf("an unjudged group carries times: %+v", items[0])
	}
	if items[0].GroupID != group.ID {
		t.Fatalf("the unjudged group is %s, want %s", items[0].GroupID, group.ID)
	}

	f.judge()
	judged := f.readinessAs("admin")
	if judged[0].Status != store.ReadinessEvaluated || judged[0].EvaluatedAt == nil {
		t.Fatalf("after a pass the group reads %+v", judged[0])
	}
	if judged[0].Verdict == domain.ReadinessReady {
		t.Fatal("a group with no restore test on record reads as ready")
	}
}

// A rule with no document behind it is this product's own and says so. Arriving
// as an empty object reads to a client as a field that failed to encode, which
// is the one thing a claim about authority must never look like.
func TestAProductRuleBasisSaysSoRatherThanArrivingEmpty(t *testing.T) {
	f := newProtectionFixture(t)
	f.create(f.coreGroup())
	f.judge()

	items := f.readinessAs("admin")
	fenced, found := readinessFindingWithCode(items[0], "restore-test.not-recorded")
	if !found {
		t.Fatalf("no fencing rule among %v", findingCodes(items[0]))
	}
	own, cited := 0, 0
	for _, basis := range fenced.Basis {
		if basis.ProductRule {
			own++
			if basis.Document != "" {
				t.Fatalf("a product rule names document %q, which reads as the name of a standard", basis.Document)
			}
			continue
		}
		cited++
		if basis.Document == "" {
			t.Fatalf("a cited basis names no document: %+v", basis)
		}
	}
	if own == 0 || cited == 0 {
		t.Fatalf("the fencing rule cites %d documents and %d of its own, want both", cited, own)
	}
	if body := f.readinessBodyAs("admin"); strings.Contains(body, `{}`) {
		t.Fatalf("an empty object reached the client: %s", body)
	}
}

func readinessFindingWithCode(group groupReadinessBody, code string) (readinessFindingBody, bool) {
	for _, event := range group.Events {
		for _, item := range event.Items {
			for _, finding := range item.Findings {
				if finding.Code == code {
					return finding, true
				}
			}
		}
	}
	return readinessFindingBody{}, false
}

// One group's verdict is read on its own too, and a group outside the reader's
// scope is refused rather than answered with an empty one.
func TestOneGroupsReadinessIsReadOnItsOwnRoute(t *testing.T) {
	f := newProtectionFixture(t)
	f.scopedTo()
	group := f.create(f.coreGroup())
	f.judge()

	got := f.as("admin", http.MethodGet, "/api/v1/dr-readiness/"+group.ID, "")
	if got.Code != http.StatusOK {
		t.Fatalf("reading one group = %d %s", got.Code, got.Body.String())
	}
	var body groupReadinessBody
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.GroupID != group.ID || body.Status != store.ReadinessEvaluated {
		t.Fatalf("one group reads %+v", body)
	}
	if missing := f.as("admin", http.MethodGet, "/api/v1/dr-readiness/pg-nobody", ""); missing.Code != http.StatusNotFound {
		t.Fatalf("a group that does not exist = %d %s", missing.Code, missing.Body.String())
	}
}

// The job must never resolve the fleet's scopes. Each call scans every
// membership and relation, and a one-minute tick would pay for it over and
// over to answer a question it does not ask: the stored verdict is the real
// one, and scope decides only what a reader is shown.
func TestTheEvaluationJobNeverResolvesTheFleetsScopes(t *testing.T) {
	f := newProtectionFixture(t)
	f.create(f.coreGroup())
	before := f.memory.ResourceScopeReads()
	f.judge()
	f.judge()
	if after := f.memory.ResourceScopeReads(); after != before {
		t.Fatalf("two passes of the job resolved the fleet's scopes %d times", after-before)
	}
	// And a read does resolve them, so the counter is counting something.
	f.readinessAs("admin")
	if f.memory.ResourceScopeReads() == before {
		t.Fatal("reading the page resolved no scopes, so this test proves nothing")
	}
}

// The yearly switchover drill is the one thing on this page that a group which
// is otherwise ready still has to be told about, and the whole regulatory
// point of recording a drill at all. It was worked out, stored, documented and
// rendered by the console, and it never reached the wire: the route builds its
// own body and nothing copied the field into it. Found by reading a real
// server's answer, where `due` was simply not a key.
func TestTheNextSwitchoverDrillIsOnTheWire(t *testing.T) {
	f := newProtectionFixture(t)
	f.create(f.coreGroup())
	f.judge()

	items := f.readinessAs("admin")
	if len(items) != 1 {
		t.Fatalf("the page shows %d groups", len(items))
	}
	if len(items[0].Due) != 1 {
		t.Fatalf("a finance group is asked for a yearly switchover drill and the answer carries %d: %s",
			len(items[0].Due), f.readinessBodyAs("admin"))
	}
	due := items[0].Due[0]
	if due.Code == "" || due.Every == "" || due.Text == "" {
		t.Errorf("the obligation arrives half empty: %+v", due)
	}
	if !due.Overdue {
		t.Error("a group that has never been switched over is not overdue")
	}
	if due.DueAt != nil || due.LastAt != nil {
		t.Errorf("a group with nothing to count a year from carries invented dates: %+v", due)
	}
	if len(due.Basis) == 0 {
		t.Fatal("the obligation cites nothing")
	}
	if due.Basis[0].Document == "" && !due.Basis[0].ProductRule {
		t.Errorf("the citation is neither a document nor this product's own rule: %+v", due.Basis[0])
	}

	// And a group the job has not reached carries the key as an empty list, so
	// a client that reads it cannot tell a missing field from no obligation.
	g2 := newProtectionFixture(t)
	g2.create(g2.coreGroup())
	if waiting := g2.readinessAs("admin"); waiting[0].Due == nil {
		t.Error("an unjudged group answers with no due list at all")
	}
}
