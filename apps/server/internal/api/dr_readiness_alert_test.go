package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// webhookFixture is a protection fixture with somewhere for its notifications
// to go, and the bodies that arrived.
type webhookFixture struct {
	*protectionFixture
	received chan string
}

func newWebhookFixture(t *testing.T) *webhookFixture {
	t.Helper()
	f := &webhookFixture{protectionFixture: newProtectionFixture(t), received: make(chan string, 8)}
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.received <- string(body)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(webhook.Close)
	f.memory.PutNotificationChannel(domain.NotificationChannel{ID: "channel-01", Name: "webhook", Type: "webhook", URL: webhook.URL, Enabled: true})
	f.memory.PutNotificationRoute(domain.NotificationRoute{ID: "route-01", Name: "everything", ChannelIDs: []string{"channel-01"}, Enabled: true})
	return f
}

// delivered is every body that arrived within the wait, which is how a test
// says "and nothing else was sent".
func (f *webhookFixture) delivered(wait time.Duration) []string {
	f.t.Helper()
	bodies := []string{}
	deadline := time.After(wait)
	for {
		select {
		case body := <-f.received:
			bodies = append(bodies, body)
		case <-deadline:
			return bodies
		}
	}
}

// A group in trouble is reported once. The stored verdict is the dedupe state,
// so nothing repeats while nothing changes and a restart does not report the
// whole fleet again.
func TestAGroupInTroubleRaisesOneAlertThatDoesNotRepeatWhileNothingChanges(t *testing.T) {
	f := newWebhookFixture(t)
	group := f.create(f.coreGroup())
	// Ten passes, as the job makes ten in ten minutes. A verdict that moved on
	// the normal movement between readings would send ten notifications, and an
	// operator alerted ten times for one unchanged group stops reading them.
	for pass := 0; pass < 10; pass++ {
		f.judge()
	}

	alert, open := f.server.openReadinessAlert(group.ID)
	if !open {
		t.Fatal("a group nobody can recover raised no alert")
	}
	// A protection group is not a resource: the console draws its "Inspect
	// resource" link and guards its Silence button on ResourceID, so a group id
	// there is a dead link and a silence covering nothing.
	if alert.ResourceID != "" {
		t.Fatalf("the alert names resource %q, want none: a group is not a resource", alert.ResourceID)
	}
	if alert.Unit != group.ID {
		t.Fatalf("the alert's unit is %q, want the group id %s", alert.Unit, group.ID)
	}
	if alert.Severity != "critical" || alert.Status != "firing" {
		t.Fatalf("the alert is %s %s, want a critical firing one", alert.Severity, alert.Status)
	}
	if !strings.Contains(alert.Summary, "Core banking") {
		t.Fatalf("the summary is %q, and a unit-bearing alert is shown verbatim, so it has to name the group", alert.Summary)
	}
	raised := 0
	for _, stored := range f.memory.ListAlerts() {
		if strings.HasPrefix(stored.ID, readinessAlertPrefix) {
			raised++
		}
	}
	if raised != 1 {
		t.Fatalf("%d readiness alerts after ten passes, want one", raised)
	}
	if bodies := f.delivered(500 * time.Millisecond); len(bodies) != 1 {
		t.Fatalf("%d notifications for one unchanged group, want one: %v", len(bodies), bodies)
	}
}

// aSave is one evaluation's answer, as the store hands it to the alert layer.
func aSave(groupID string, before, now domain.ReadinessVerdict) store.ReadinessSave {
	return store.ReadinessSave{
		Readiness: domain.GroupReadiness{GroupID: groupID, Verdict: now},
		Before:    before, Changed: before != now,
	}
}

// A group that gets better is news too, and the alert stays open while the
// group is still short of ready: a group that is no longer unrecoverable has
// not recovered.
func TestAGroupGettingBetterIsToldSoWithoutBeingCalledResolved(t *testing.T) {
	f := newWebhookFixture(t)
	created := f.create(f.coreGroup())
	group, _ := f.memory.ProtectionGroup(created.ID)
	members := f.memory.ProtectionMembers(group.ID)
	now := time.Now().UTC()

	f.server.readinessAlert(group, members, aSave(group.ID, "", domain.ReadinessNotRecoverable), false, now)
	first := f.delivered(500 * time.Millisecond)
	if len(first) != 1 || !strings.Contains(first[0], "firing") {
		t.Fatalf("raising the alert delivered %v, want one firing notification", first)
	}
	started, _ := f.server.openReadinessAlert(group.ID)

	f.server.readinessAlert(group, members, aSave(group.ID, domain.ReadinessNotRecoverable, domain.ReadinessNeedsWork), false, now.Add(time.Minute))
	better, open := f.server.openReadinessAlert(group.ID)
	if !open || better.Status != "firing" {
		t.Fatalf("a group that is better but not ready = %+v, want an alert still open", better)
	}
	if better.Severity != "warning" {
		t.Fatalf("the alert is %s, want the better severity", better.Severity)
	}
	if !better.StartedAt.Equal(started.StartedAt) {
		t.Fatalf("the alert restarted its clock at %s, want %s: it is the same trouble carrying on", better.StartedAt, started.StartedAt)
	}
	// Getting better notifies, and does not say "resolved". The notification
	// layer puts that word in the title on every channel, so a group that is
	// merely less bad than it was would be announced as finished: an operator
	// skimming titles would read "resolved" over a group whose recoverability
	// still cannot be told. Only reaching ready earns the word.
	recovery := f.delivered(500 * time.Millisecond)
	if len(recovery) != 1 || !strings.Contains(recovery[0], "firing") {
		t.Fatalf("getting better delivered %v, want one firing notification carrying the better severity", recovery)
	}
	if strings.Contains(recovery[0], "resolved") {
		t.Fatalf("a group that is better but still not recoverable was announced as resolved: %s", recovery[0])
	}

	f.server.readinessAlert(group, members, aSave(group.ID, domain.ReadinessNeedsWork, domain.ReadinessReady), false, now.Add(2*time.Minute))
	if _, open := f.server.openReadinessAlert(group.ID); open {
		t.Fatal("a group that is ready still carries an open alert")
	}
	closed, _ := f.memory.Alert(readinessAlertPrefix + group.ID)
	if closed.Status != "resolved" || closed.ResolvedAt == nil {
		t.Fatalf("the alert of a ready group is %+v, want resolved", closed)
	}
	if done := f.delivered(500 * time.Millisecond); len(done) != 1 || !strings.Contains(done[0], "resolved") {
		t.Fatalf("a group reaching ready delivered %v, want one resolved notification", done)
	}
}

// Planned work is planned work. A group whose every member node is under an
// active silence raises nothing; one with a member outside the silence is still
// reported, because part of it is not planned work.
func TestAGroupWhoseEveryMemberNodeIsSilencedRaisesNothing(t *testing.T) {
	f := newWebhookFixture(t)
	created := f.create(f.coreGroup())
	group, _ := f.memory.ProtectionGroup(created.ID)
	members := f.memory.ProtectionMembers(group.ID)
	now := time.Now().UTC()
	f.memory.PutAlertSilence(domain.AlertSilence{
		ID: "silence-a", Name: "node-01 maintenance", ResourceIDs: []string{f.nodeA},
		StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour), CreatedBy: "admin",
	})

	f.server.readinessAlert(group, members, aSave(group.ID, "", domain.ReadinessNotRecoverable), false, now)
	if _, open := f.server.openReadinessAlert(group.ID); !open {
		t.Fatal("a group with one member outside the silence raised nothing")
	}
	f.server.closeReadinessAlert(group.ID, now)

	f.memory.PutAlertSilence(domain.AlertSilence{
		ID: "silence-b", Name: "node-02 maintenance", ResourceIDs: []string{f.nodeB},
		StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour), CreatedBy: "admin",
	})
	f.server.readinessAlert(group, members, aSave(group.ID, "", domain.ReadinessNotRecoverable), false, now)
	if alert, open := f.server.openReadinessAlert(group.ID); open {
		t.Fatalf("a wholly silenced group raised %+v", alert)
	}
	// And it still closes its alert when it reaches ready, so a silence cannot
	// leave an alert open about a recovery that now works.
	f.server.readinessAlert(group, members, aSave(group.ID, "", domain.ReadinessNotRecoverable), false, now)
	f.memory.DeleteAlertSilence("silence-b")
	f.server.readinessAlert(group, members, aSave(group.ID, domain.ReadinessNotRecoverable, domain.ReadinessReady), false, now)
	if _, open := f.server.openReadinessAlert(group.ID); open {
		t.Fatal("a group that reached ready kept its alert open")
	}
}

// A route scoped to part of the fleet hears about a group that holds a node in
// that part, and about no other group.
func TestANotificationRouteHearsAboutAGroupHoldingOneOfItsNodes(t *testing.T) {
	f := newWebhookFixture(t)
	f.scopedTo()
	f.memory.PutNotificationRoute(domain.NotificationRoute{
		ID: "route-01", Name: "busan", ChannelIDs: []string{"channel-01"}, ScopePath: "busan", Enabled: true,
	})
	created := f.create(f.coreGroup())
	group, _ := f.memory.ProtectionGroup(created.ID)
	members := f.memory.ProtectionMembers(group.ID)
	now := time.Now().UTC()

	f.server.readinessAlert(group, members, aSave(group.ID, "", domain.ReadinessNotRecoverable), false, now)
	if bodies := f.delivered(500 * time.Millisecond); len(bodies) != 1 {
		t.Fatalf("the Busan route heard %v about a group holding a Busan node, want one notification", bodies)
	}
	f.server.closeReadinessAlert(group.ID, now)

	// The same group, with only its Seoul member: the Busan route holds none
	// of its nodes and hears nothing.
	seoulOnly := []domain.ProtectionMember{{NodeID: f.nodeA, Service: "mysql.service", StartOrder: 1}}
	f.server.readinessAlert(group, seoulOnly, aSave(group.ID, "", domain.ReadinessNotRecoverable), false, now)
	if bodies := f.delivered(500 * time.Millisecond); len(bodies) != 0 {
		t.Fatalf("the Busan route heard %v about a group holding no Busan node", bodies)
	}
}

// A readiness alert names its group, its verdict and what to do about it, and
// the alert carries no resource at all. Resource scope therefore answered
// nothing about it and it went to everybody who may read alerts, which told a
// reader scoped out of a group that the group exists and that its recovery is
// broken.
func TestAReadinessAlertIsShownOnlyToAReaderOfItsGroup(t *testing.T) {
	f := newProtectionFixture(t)
	group := f.create(f.coreGroup())
	f.judge()

	// Two readers who may both read the whole fleet's alerts, and who may read
	// protection groups in different regions. The group this alert is about is
	// tagged region=kr. It is the ordinary shape of a site operator: alerts
	// everywhere, and the recovery plans of their own region.
	f.server.access.PutRole(access.Role{ID: "role-alerts", Name: "Alerts",
		Permissions: []access.Permission{{Resource: "alerts", Action: "read"}}})
	f.server.access.PutRole(access.Role{ID: "role-groups", Name: "Groups",
		Permissions: []access.Permission{{Resource: "protection-groups", Action: "read"}}})
	f.server.access.PutScope(access.Scope{ID: "scope-fleet", Name: "fleet", Paths: []string{"*"}})
	f.server.access.PutScope(access.Scope{ID: "scope-kr", Name: "kr", Paths: []string{"*"},
		Tags: map[string]string{"region": "kr"}})
	f.server.access.PutScope(access.Scope{ID: "scope-jp", Name: "jp", Paths: []string{"*"},
		Tags: map[string]string{"region": "jp"}})
	for _, subject := range []string{"park", "song"} {
		f.server.access.PutBinding(access.Binding{ID: "b-alerts-" + subject, SubjectID: subject,
			RoleID: "role-alerts", ScopeID: "scope-fleet"})
	}
	f.server.access.PutBinding(access.Binding{ID: "b-park", SubjectID: "park", RoleID: "role-groups", ScopeID: "scope-kr"})
	f.server.access.PutBinding(access.Binding{ID: "b-song", SubjectID: "song", RoleID: "role-groups", ScopeID: "scope-jp"})

	// An alert about nothing in particular, which is every other alert that
	// carries no resource: its behaviour must not change.
	now := time.Now().UTC()
	f.memory.PutAlert(domain.Alert{ID: "alert-fleet", Name: "Fleet", Severity: "warning",
		Status: "firing", Summary: "a fleet-wide alert about no resource",
		StartedAt: now, UpdatedAt: now})

	reader := f.as("park", http.MethodGet, "/api/v1/alerts", "").Body.String()
	if !strings.Contains(reader, readinessAlertPrefix+group.ID) {
		t.Fatalf("a reader of the group is not shown its readiness alert:\n%s", reader)
	}
	outsider := f.as("song", http.MethodGet, "/api/v1/alerts", "").Body.String()
	if strings.Contains(outsider, readinessAlertPrefix+group.ID) || strings.Contains(outsider, "Core banking") {
		t.Fatalf("a reader scoped out of the group is shown its readiness alert, group name and all:\n%s", outsider)
	}
	if !strings.Contains(outsider, "alert-fleet") {
		t.Fatalf("an ordinary alert about no resource stopped being shown:\n%s", outsider)
	}
	// And the export of the same list follows it, because an export a reader
	// cannot be shown on screen is the same disclosure in a file.
	export := f.as("song", http.MethodGet, "/api/v1/alerts/export?format=csv&range=7d", "").Body.String()
	if strings.Contains(export, "Core banking") {
		t.Fatalf("the alert export shows a group the reader may not read:\n%s", export)
	}
}

// A drill switches a group over for real, so its evidence moves for real, so
// this alert fires for real -- at whatever hour the drill was approved for, to
// whoever is on call, saying a bank's ledger cannot be recovered.
//
// The marking goes in the title, not only in the body. A title is what an
// on-call engineer reads in passing at three in the morning, and one who starts
// a real incident response to a drill has been failed by this product rather
// than by their own judgement.
func TestAnAlertRaisedDuringADrillSaysSoInItsTitle(t *testing.T) {
	f := newWebhookFixture(t)
	created := f.create(f.coreGroup())
	group, _ := f.memory.ProtectionGroup(created.ID)
	members := f.memory.ProtectionMembers(group.ID)
	now := time.Now().UTC()

	f.server.readinessAlert(group, members, aSave(group.ID, "", domain.ReadinessNotRecoverable), true, now)
	raised, open := f.server.openReadinessAlert(group.ID)
	if !open {
		t.Fatal("a drill raised no readiness alert at all")
	}
	if !strings.HasPrefix(raised.Name, domain.DrillWords(true)) {
		t.Fatalf("the alert is called %q, and a reader skimming a title cannot tell it from a real disaster", raised.Name)
	}
	// And the body says what to do about it, which is to read the declaration
	// rather than to start an incident.
	for _, want := range []string{"IN PROGRESS", "a second person", "declaration"} {
		if !strings.Contains(raised.Summary, want) {
			t.Fatalf("the alert body does not say %q: %s", want, raised.Summary)
		}
	}
	delivered := f.delivered(500 * time.Millisecond)
	if len(delivered) != 1 || !strings.Contains(delivered[0], domain.DrillWords(true)) {
		t.Fatalf("what was delivered does not carry the drill marking: %v", delivered)
	}
}

// And the other direction, which matters more: a real disaster is never
// marked as a drill.
func TestAnAlertForARealDisasterIsNeverMarkedAsADrill(t *testing.T) {
	f := newWebhookFixture(t)
	created := f.create(f.coreGroup())
	group, _ := f.memory.ProtectionGroup(created.ID)
	members := f.memory.ProtectionMembers(group.ID)

	f.server.readinessAlert(group, members, aSave(group.ID, "", domain.ReadinessNotRecoverable),
		false, time.Now().UTC())
	raised, open := f.server.openReadinessAlert(group.ID)
	if !open {
		t.Fatal("no readiness alert was raised")
	}
	if strings.Contains(raised.Name, domain.DrillWords(true)) ||
		strings.Contains(raised.Summary, domain.DrillWords(true)) {
		t.Fatalf("a real disaster is marked as a drill: %q / %q", raised.Name, raised.Summary)
	}
}
