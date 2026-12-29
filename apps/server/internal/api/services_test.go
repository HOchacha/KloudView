package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// Service rows as an agent that reports service discovery sends them. Every
// row carries a dataPaths key; its value is the news.
const (
	// A service with candidate data paths, each with the signal behind it.
	mysqlRow = `{"name":"mysql.service","load":"loaded","active":"active","sub":"running","kind":"unit",` +
		`"dataPaths":[{"path":"/var/lib/mysql","signal":"database-data-directory"},{"path":"/var/log/mysql","signal":"logs-directory"}],` +
		`"configPaths":[{"path":"/etc/mysql","signal":"configuration-directory"}],"dependsOn":["network.target"],"needsMounts":["/var/lib/mysql"],"listenPort":3306}`
	// A service that was looked at and writes nothing.
	sshRow = `{"name":"ssh.service","load":"loaded","active":"active","sub":"running","kind":"unit",` +
		`"dataPaths":[],"configPaths":[{"path":"/lib/systemd/system/ssh.service","signal":"unit-file"}],"listenPort":22}`
	// A unit outside the agent's DR filter: still reported, so a service rule
	// watching it does not read it as absent, and carrying no detail.
	oneshotRow = `{"name":"apparmor.service","load":"loaded","active":"active","sub":"exited","dataPaths":null}`
	// A unit the agent was refused the properties of.
	lockedRow = `{"name":"locked.service","load":"loaded","active":"active","sub":"running","kind":"unit","dataPaths":null,"unreadable":"properties"}`
	// A container with a bind mount.
	redisRow = `{"name":"redis","load":"loaded","active":"active","sub":"running","kind":"container","containerId":"abc123","image":"redis:7",` +
		`"dataPaths":[{"path":"/srv/redis","signal":"bind-mount"}]}`
)

// serviceModelFixture is a server with one node whose agent reports service
// discovery.
type serviceModelFixture struct {
	t       *testing.T
	memory  *store.Memory
	server  *Server
	handler http.Handler
	agent   enrollResponse
	nodeID  string
}

func newServiceModelFixture(t *testing.T) *serviceModelFixture {
	t.Helper()
	memory := store.NewMemory()
	server := New(memory, "test-token", "")
	f := &serviceModelFixture{t: t, memory: memory, server: server, handler: server.Handler()}
	f.agent = f.enrol("node-01", `["inventory","services"]`)
	f.nodeID = f.agent.Agent.NodeID
	return f
}

// enrol brings up an agent, advertising the capabilities given.
func (f *serviceModelFixture) enrol(hostname, capabilities string) enrollResponse {
	f.t.Helper()
	body := `{"token":"test-token","hostname":"` + hostname + `","version":"0.1.0","protocolVersion":"1","capabilities":` + capabilities + `}`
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

// as calls as a subject. A subject and a scope path are written together,
// separated by a space, where the request has to name the scope it asks about.
func (f *serviceModelFixture) as(subject, method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	subject, scope, _ := strings.Cut(subject, " ")
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("X-KloudView-Subject", subject)
	if scope != "" {
		request.Header.Set("X-KloudView-Scope", scope)
	}
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

func (f *serviceModelFixture) call(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.as("admin", method, path, body)
}

// report posts an inventory listing these service rows, from the given agent.
func (f *serviceModelFixture) reportAs(agent enrollResponse, rows ...string) {
	f.t.Helper()
	body := `{"hostname":"node-01","services":[` + strings.Join(rows, ",") + `]}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+agent.Agent.ID+"/inventory", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		f.t.Fatalf("inventory = %d %s", recorder.Code, recorder.Body.String())
	}
}

func (f *serviceModelFixture) report(rows ...string) {
	f.t.Helper()
	f.reportAs(f.agent, rows...)
}

// serviceList is the answer of a per-node services read.
type serviceList struct {
	Items                       []domain.NodeService `json:"items"`
	ObservedAt                  *time.Time           `json:"observedAt"`
	Status                      string               `json:"status"`
	Truncated                   bool                 `json:"truncated"`
	ContainerRuntimesUnreadable []string             `json:"containerRuntimesUnreadable"`
}

// postInventory sends one inventory body as the fixture's agent, for the
// readings that ride beside the services list.
func (f *serviceModelFixture) postInventory(body string) {
	f.t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/inventory", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+f.agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		f.t.Fatalf("inventory = %d %s", recorder.Code, recorder.Body.String())
	}
}

func (l serviceList) byName(name string) (domain.NodeService, bool) {
	for _, item := range l.Items {
		if item.Name == name {
			return item, true
		}
	}
	return domain.NodeService{}, false
}

func (f *serviceModelFixture) services() serviceList {
	f.t.Helper()
	return f.servicesOf(f.nodeID)
}

func (f *serviceModelFixture) servicesOf(nodeID string) serviceList {
	f.t.Helper()
	got := f.call(http.MethodGet, "/api/v1/resources/"+nodeID+"/services", "")
	var body serviceList
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil || got.Code != http.StatusOK {
		f.t.Fatalf("services = %d %s", got.Code, got.Body.String())
	}
	return body
}

// An operator opens a node and sees which services run on it, which of them
// hold data that would need protecting, and what each verdict rests on.
func TestANodesServicesCarryTheirDataPathsAndTheSignalBehindEach(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(mysqlRow, sshRow, oneshotRow, lockedRow, redisRow)

	list := f.services()
	if list.Status != serviceStatusOK {
		t.Fatalf("list status = %q, want %q", list.Status, serviceStatusOK)
	}
	mysql, ok := list.byName("mysql.service")
	if !ok {
		t.Fatalf("mysql is not listed: %+v", list.Items)
	}
	if mysql.StatefulCandidate != domain.StatefulYes || mysql.StatefulReason != "database-data-directory, logs-directory" {
		t.Fatalf("mysql = %q because %q, want yes with both signals", mysql.StatefulCandidate, mysql.StatefulReason)
	}
	if len(mysql.DataPaths) != 2 || mysql.DataPaths[0].Path != "/var/lib/mysql" || mysql.DataPaths[0].Signal != "database-data-directory" {
		t.Fatalf("mysql data paths = %+v", mysql.DataPaths)
	}
	if len(mysql.ConfigPaths) != 1 || mysql.ConfigPaths[0].Signal != "configuration-directory" {
		t.Fatalf("mysql config paths = %+v", mysql.ConfigPaths)
	}
	if mysql.State != domain.ServiceActive || mysql.Sub != "running" || mysql.ListenPort != 3306 {
		t.Fatalf("mysql = %+v", mysql)
	}
	if len(mysql.NeedsMounts) != 1 || len(mysql.DependsOn) != 1 {
		t.Fatalf("mysql dependencies = %v %v", mysql.DependsOn, mysql.NeedsMounts)
	}
	if list.ObservedAt == nil {
		t.Fatal("the list does not say when it was observed")
	}

	// A service that was looked at and writes nothing is "no", which is an
	// answer, and a container's bind mount is a candidate like any other.
	if ssh, _ := list.byName("ssh.service"); ssh.StatefulCandidate != domain.StatefulNo || ssh.StatefulReason != "" || len(ssh.DataPaths) != 0 {
		t.Fatalf("ssh = %q because %q with %+v, want no", ssh.StatefulCandidate, ssh.StatefulReason, ssh.DataPaths)
	}
	redis, _ := list.byName("redis")
	if redis.Kind != domain.ServiceContainer || redis.StatefulCandidate != domain.StatefulYes || redis.StatefulReason != "bind-mount" || redis.Image != "redis:7" || redis.ContainerID != "abc123" {
		t.Fatalf("redis = %+v", redis)
	}

	// A unit whose properties could not be read is unknown with the reason,
	// never "no": nothing was looked at.
	locked, ok := list.byName("locked.service")
	if !ok || locked.StatefulCandidate != domain.StatefulUnknown || locked.StatefulReason != "properties" || locked.Unreadable != "properties" {
		t.Fatalf("the unreadable unit = %+v (listed %v)", locked, ok)
	}

	// A unit outside the agent's DR filter is still in the agent's report, so
	// a service rule watching it does not read it as absent, and is not a
	// service this model is about.
	if _, listed := list.byName("apparmor.service"); listed {
		t.Fatalf("a unit with no discovery detail was listed as a service: %+v", list.Items)
	}
}

// An agent older than service discovery reports the four columns list-units
// prints and nothing else. Its node is not a node holding nothing: every
// service is listed with the question open, and the answer says the agent does
// not report it rather than saying there is nothing to protect.
func TestAnAgentOlderThanServiceDiscoveryIsUnknownAndNotNothing(t *testing.T) {
	f := newServiceModelFixture(t)
	old := f.enrol("node-02", `["inventory"]`)
	f.reportAs(old,
		`{"name":"mysql.service","load":"loaded","active":"active","sub":"running"}`,
		`{"name":"nginx.service","load":"loaded","active":"failed","sub":"failed"}`)

	list := f.servicesOf(old.Agent.NodeID)
	if list.Status != serviceStatusNotReported {
		t.Fatalf("an agent that reports no discovery reads %q, want %q", list.Status, serviceStatusNotReported)
	}
	if len(list.Items) != 2 {
		t.Fatalf("%d items, want both services listed", len(list.Items))
	}
	for _, service := range list.Items {
		if service.StatefulCandidate != domain.StatefulUnknown {
			t.Fatalf("%s = %q, want unknown and never no", service.Name, service.StatefulCandidate)
		}
		if service.StatefulReason != reasonAgentUpdate {
			t.Fatalf("%s is unknown because %q, want %q", service.Name, service.StatefulReason, reasonAgentUpdate)
		}
	}
	// What it does report still reads: nginx is failed.
	if nginx, _ := list.byName("nginx.service"); nginx.State != domain.ServiceFailed {
		t.Fatalf("nginx = %q, want failed", nginx.State)
	}
}

// An agent that reports discovery and a node that runs nothing stateful are
// not the same answer as an agent that cannot say.
func TestANodeThatReportsNoServicesIsToldApartFromOneThatCannotSay(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report()
	if list := f.services(); list.Status != serviceStatusOK || len(list.Items) != 0 {
		t.Fatalf("an empty list from a discovery agent = %q with %d items, want ok and none", list.Status, len(list.Items))
	}
	// A report with no services list at all is unknown, not empty: systemctl
	// was not read.
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/inventory", strings.NewReader(`{"hostname":"node-01"}`))
	request.Header.Set("Authorization", "Bearer "+f.agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if list := f.services(); list.Status != serviceStatusUnreadable {
		t.Fatalf("a report with no services list reads %q, want %q", list.Status, serviceStatusUnreadable)
	}
}

// A report older than twice the collection cadence says nothing about now,
// whatever it carries.
func TestAStaleReportSaysNothingAboutANodesServices(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(mysqlRow)
	inventory, _ := f.memory.Inventory(f.agent.Agent.ID)
	inventory.ObservedAt = time.Now().UTC().Add(-11 * time.Minute)
	f.memory.PutInventory(inventory)

	list := f.services()
	if list.Status != serviceStatusStale || len(list.Items) != 0 {
		t.Fatalf("an 11-minute-old report = %q with %d items, want stale and none", list.Status, len(list.Items))
	}
}

// fleetList is the answer of the list across the fleet.
type fleetList struct {
	Items        []fleetService `json:"items"`
	Total        int            `json:"total"`
	Limit        int            `json:"limit"`
	Offset       int            `json:"offset"`
	UnknownNodes int            `json:"unknownNodes"`
}

func (f *serviceModelFixture) fleet(subject, query string) fleetList {
	f.t.Helper()
	got := f.as(subject, http.MethodGet, "/api/v1/services"+query, "")
	var body fleetList
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil || got.Code != http.StatusOK {
		f.t.Fatalf("fleet services = %d %s", got.Code, got.Body.String())
	}
	return body
}

// Someone scoped to part of the fleet sees the services of their own nodes and
// no others'.
func TestTheFleetServiceListShowsOnlyNodesInScope(t *testing.T) {
	f := newServiceModelFixture(t)
	other := f.enrol("node-02", `["inventory","services"]`)
	f.report(mysqlRow)
	f.reportAs(other, redisRow)

	f.memory.PutGroup(domain.Group{ID: "grp-seoul", Name: "seoul", Type: "site", Path: "seoul"})
	f.memory.PutMembership(domain.GroupMembership{ID: "m-seoul", GroupID: "grp-seoul", ResourceID: f.nodeID})
	f.server.access.PutRole(access.Role{ID: "role-services", Name: "Services", Permissions: []access.Permission{{Resource: "services", Action: "read"}}})
	f.server.access.PutScope(access.Scope{ID: "scope-seoul", Name: "seoul", Paths: []string{"seoul"}})
	f.server.access.PutBinding(access.Binding{ID: "b-seoul", SubjectID: "user-seoul", RoleID: "role-services", ScopeID: "scope-seoul"})

	all := f.fleet("admin", "")
	if all.Total != 2 {
		t.Fatalf("the whole fleet = %d services, want 2: %+v", all.Total, all.Items)
	}
	scoped := f.fleet("user-seoul seoul", "")
	if scoped.Total != 1 || scoped.Items[0].NodeID != f.nodeID || scoped.Items[0].Name != "mysql.service" {
		t.Fatalf("a subject scoped to seoul sees %+v, want only its own node's service", scoped.Items)
	}
	if scoped.UnknownNodes != 0 {
		t.Fatalf("unknownNodes = %d for one live node in scope", scoped.UnknownNodes)
	}
}

// The fleet list answers the questions a site asks before a recovery: what
// holds data, what kind it is, where it is, and what it is called.
func TestTheFleetServiceListFilters(t *testing.T) {
	f := newServiceModelFixture(t)
	other := f.enrol("node-02", `["inventory","services"]`)
	f.report(mysqlRow, sshRow, lockedRow)
	f.reportAs(other, redisRow)
	site := f.call(http.MethodPost, "/api/v1/sites", `{"name":"Seoul","role":"primary","nodeIds":["`+f.nodeID+`"]}`)
	var created siteBody
	if err := json.Unmarshal(site.Body.Bytes(), &created); err != nil || site.Code != http.StatusCreated {
		t.Fatalf("site = %d %s", site.Code, site.Body.String())
	}

	for query, want := range map[string][]string{
		"":                               {"mysql.service", "ssh.service", "locked.service", "redis"},
		"?stateful=yes":                  {"mysql.service", "redis"},
		"?stateful=no":                   {"ssh.service"},
		"?stateful=unknown":              {"locked.service"},
		"?kind=container":                {"redis"},
		"?state=active":                  {"mysql.service", "ssh.service", "locked.service", "redis"},
		"?q=mysql":                       {"mysql.service"},
		"?q=/var/lib/mysql":              {"mysql.service"},
		"?site=" + created.ID:            {"mysql.service", "ssh.service", "locked.service"},
		"?site=" + created.ID + "&q=ssh": {"ssh.service"},
	} {
		got := []string{}
		for _, item := range f.fleet("admin", query).Items {
			got = append(got, item.Name)
		}
		if len(got) != len(want) {
			t.Fatalf("%q returned %v, want %v", query, got, want)
		}
		for _, name := range want {
			if !strings.Contains(strings.Join(got, ","), name) {
				t.Fatalf("%q returned %v, want %v", query, got, want)
			}
		}
	}
	// Each row says where it runs, so the list reads without a second call.
	for _, item := range f.fleet("admin", "?site="+created.ID).Items {
		if item.NodeID != f.nodeID || item.SiteID != created.ID || item.SiteName != "Seoul" {
			t.Fatalf("row %+v does not name its node and site", item)
		}
	}
}

// An operator reading an empty fleet list has to be able to tell "nothing runs
// here" from "nobody could say".
func TestTheFleetServiceListCountsNodesThatCouldNotSay(t *testing.T) {
	f := newServiceModelFixture(t)
	old := f.enrol("node-02", `["inventory"]`)
	f.reportAs(old, `{"name":"mysql.service","load":"loaded","active":"active","sub":"running"}`)
	// f's own agent has reported nothing at all, and node-02's agent reports
	// no discovery: two nodes, neither able to answer.
	if got := f.fleet("admin", "?stateful=yes"); got.Total != 0 || got.UnknownNodes != 2 {
		t.Fatalf("stateful=yes over two silent nodes = %d rows and %d unknown nodes, want 0 and 2", got.Total, got.UnknownNodes)
	}
}

// confirm records an operator's decision about one service.
func (f *serviceModelFixture) confirm(name, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.call(http.MethodPut, "/api/v1/resources/"+f.nodeID+"/services/"+name, body)
}

// An operator's confirmation is theirs. A new report from the agent rewrites
// what the agent discovered and never what the operator decided.
func TestAConfirmationSurvivesANewReport(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(mysqlRow, sshRow)
	got := f.confirm("mysql.service", `{"operatorStateful":"yes","operatorDataPaths":["/var/lib/mysql","/srv/dump"],"operatorNote":"replicated nightly","healthCheck":{"type":"listen-port","port":3306}}`)
	if got.Code != http.StatusOK {
		t.Fatalf("confirm = %d %s", got.Code, got.Body.String())
	}

	// The same service is reported again, now failed and with one path fewer.
	f.report(`{"name":"mysql.service","load":"loaded","active":"failed","sub":"failed","kind":"unit","dataPaths":[{"path":"/var/lib/mysql","signal":"state-directory"}]}`, sshRow)
	mysql, ok := f.services().byName("mysql.service")
	if !ok {
		t.Fatalf("mysql vanished after a new report: %+v", f.services().Items)
	}
	if !mysql.Confirmed || mysql.ConfirmedBy != "admin" || mysql.OperatorNote != "replicated nightly" {
		t.Fatalf("the confirmation did not survive the report: %+v", mysql)
	}
	if strings.Join(mysql.OperatorDataPaths, ",") != "/var/lib/mysql,/srv/dump" {
		t.Fatalf("the operator's paths after a report = %v", mysql.OperatorDataPaths)
	}
	if mysql.HealthCheck.Type != domain.HealthCheckListenPort || mysql.HealthCheck.Port != 3306 {
		t.Fatalf("the operator's health check after a report = %+v", mysql.HealthCheck)
	}
	// And the report still rewrites what the report is about.
	if mysql.State != domain.ServiceFailed || len(mysql.DataPaths) != 1 || mysql.DataPaths[0].Signal != "state-directory" {
		t.Fatalf("the new report did not take: %+v", mysql)
	}
	if mysql.Missing {
		t.Fatal("a service the report still lists reads as missing")
	}
	if mysql.FirstSeenAt == nil || mysql.LastSeenAt == nil || mysql.LastSeenAt.Before(*mysql.FirstSeenAt) {
		t.Fatalf("first seen %v, last seen %v", mysql.FirstSeenAt, mysql.LastSeenAt)
	}
	// An unconfirmed service carries nobody's decision.
	if ssh, _ := f.services().byName("ssh.service"); ssh.Confirmed || ssh.ConfirmedAt != nil || ssh.FirstSeenAt != nil {
		t.Fatalf("an unconfirmed service reads as confirmed: %+v", ssh)
	}
}

// A confirmed service that stops being reported is news, not a row to delete.
// An unconfirmed one that stops being reported simply stops being listed.
func TestAConfirmedServiceThatDisappearsReadsAsMissing(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(mysqlRow, sshRow)
	if got := f.confirm("mysql.service", `{"operatorStateful":"yes"}`); got.Code != http.StatusOK {
		t.Fatalf("confirm = %d %s", got.Code, got.Body.String())
	}
	before, _ := f.services().byName("mysql.service")

	f.report(sshRow)
	list := f.services()
	mysql, ok := list.byName("mysql.service")
	if !ok {
		t.Fatalf("a confirmed service was deleted when the report stopped carrying it: %+v", list.Items)
	}
	if !mysql.Missing || mysql.State != domain.ServiceAbsent || !mysql.Confirmed {
		t.Fatalf("the vanished service = %+v, want missing, absent and still confirmed", mysql)
	}
	if mysql.StatefulCandidate != domain.StatefulUnknown || mysql.StatefulReason != reasonServiceMissing {
		t.Fatalf("the vanished service's verdict = %q because %q", mysql.StatefulCandidate, mysql.StatefulReason)
	}
	// It keeps the moment it was last there, rather than reading as present now.
	if mysql.LastSeenAt == nil || before.LastSeenAt == nil || !mysql.LastSeenAt.Equal(*before.LastSeenAt) {
		t.Fatalf("last seen moved from %v to %v after the service went away", before.LastSeenAt, mysql.LastSeenAt)
	}
	// The one nobody confirmed and the report no longer carries is simply gone.
	f.report(mysqlRow)
	if _, listed := f.services().byName("ssh.service"); listed {
		t.Fatalf("an unconfirmed service that stopped being reported is still listed: %+v", f.services().Items)
	}
	// And the confirmed one coming back stops being missing.
	if mysql, _ := f.services().byName("mysql.service"); mysql.Missing {
		t.Fatal("a service that came back still reads as missing")
	}
}

// auditEvents reads the audit log for one action.
func (f *serviceModelFixture) auditEvents(action string) []domain.AuditEvent {
	f.t.Helper()
	got := f.call(http.MethodGet, "/api/v1/audit-events?action="+action, "")
	var body struct{ Items []domain.AuditEvent }
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil || got.Code != http.StatusOK {
		f.t.Fatalf("audit events = %d %s", got.Code, got.Body.String())
	}
	return body.Items
}

// The decision the whole model rests on is recorded field by field, so a later
// reader can see what an operator corrected and not merely that they saved.
func TestAConfirmationIsAuditedWithTheFieldsThatChanged(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(mysqlRow)
	f.confirm("mysql.service", `{"operatorStateful":"yes","operatorNote":"holds the billing database"}`)

	events := f.auditEvents(domain.AuditServiceDecision)
	if len(events) != 1 {
		t.Fatalf("a confirmation wrote %d events, want 1: %+v", len(events), events)
	}
	first := events[0]
	if first.Actor != "admin" || first.Metadata["change"] != "confirmed" || first.Metadata["service"] != "mysql.service" || first.Metadata["resourceId"] != f.nodeID {
		t.Fatalf("the event = %+v", first)
	}
	if !strings.Contains(first.Metadata["fields"], `"field":"stateful"`) || !strings.Contains(first.Metadata["fields"], `"field":"note"`) {
		t.Fatalf("the event does not name the fields: %s", first.Metadata["fields"])
	}

	// A correction names what it changed and what it changed from.
	f.confirm("mysql.service", `{"operatorStateful":"no","operatorNote":"holds the billing database"}`)
	events = f.auditEvents(domain.AuditServiceDecision)
	if len(events) != 2 {
		t.Fatalf("a correction wrote %d events in all, want 2", len(events))
	}
	var fields []fieldChange
	for _, event := range events {
		if event.Metadata["change"] == "updated" {
			if err := json.Unmarshal([]byte(event.Metadata["fields"]), &fields); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(fields) != 1 || fields[0].Field != "stateful" || string(fields[0].From) != `"yes"` || string(fields[0].To) != `"no"` {
		t.Fatalf("the correction recorded %+v, want stateful yes to no alone", fields)
	}
}

// Confirming twice with the same body leaves the same record.
func TestConfirmingTwiceIsTheSameRecord(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(mysqlRow)
	body := `{"operatorStateful":"yes","operatorDataPaths":["/var/lib/mysql"],"healthCheck":{"type":"unit-active"}}`
	f.confirm("mysql.service", body)
	first, _ := f.memory.ServiceDecision(f.nodeID, "mysql.service")
	f.confirm("mysql.service", body)
	second, _ := f.memory.ServiceDecision(f.nodeID, "mysql.service")
	first.ConfirmedAt, second.ConfirmedAt = time.Time{}, time.Time{}
	if plainJSON(first) != plainJSON(second) {
		t.Fatalf("confirming twice gave %s then %s", plainJSON(first), plainJSON(second))
	}
}

// A correction made in error is undone by sending the decision back empty.
func TestAnOperatorClearsACorrection(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(sshRow)
	f.confirm("ssh.service", `{"operatorStateful":"yes","operatorDataPaths":["/srv/wrong"],"operatorNote":"a mistake"}`)
	if ssh, _ := f.services().byName("ssh.service"); ssh.OperatorStateful != domain.StatefulYes {
		t.Fatalf("the correction was not taken: %+v", ssh)
	}
	if got := f.confirm("ssh.service", `{"operatorStateful":"","operatorDataPaths":[]}`); got.Code != http.StatusOK {
		t.Fatalf("clearing = %d %s", got.Code, got.Body.String())
	}
	ssh, _ := f.services().byName("ssh.service")
	if ssh.OperatorStateful != "" || len(ssh.OperatorDataPaths) != 0 || ssh.OperatorNote != "" {
		t.Fatalf("after clearing: %+v", ssh)
	}
	// The service is back to its discovered verdict, and is still confirmed:
	// somebody did look at it.
	if ssh.StatefulCandidate != domain.StatefulNo || !ssh.Confirmed {
		t.Fatalf("after clearing the verdict is %q, confirmed %v", ssh.StatefulCandidate, ssh.Confirmed)
	}
}

// A decision is written by a person, so what they type is bounded and checked.
func TestAConfirmationChecksWhatTheOperatorTyped(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(mysqlRow)
	for body, code := range map[string]string{
		`{"operatorStateful":"maybe"}`:                               "invalid_stateful",
		`{"operatorDataPaths":["var/lib/mysql"]}`:                    "invalid_path",
		`{"operatorDataPaths":["/var/lib/mysql/"]}`:                  "invalid_path",
		`{"operatorDataPaths":["/a","/a"]}`:                          "invalid_path",
		`{"healthCheck":{"type":"ping"}}`:                            "invalid_health_check",
		`{"healthCheck":{"type":"listen-port"}}`:                     "invalid_health_check",
		`{"healthCheck":{"type":"unit-active","port":3306}}`:         "invalid_health_check",
		`{"operatorNote":"` + repeat("n", serviceNoteLimit+1) + `"}`: "invalid_note",
	} {
		got := f.confirm("mysql.service", body)
		if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), code) {
			t.Fatalf("%s = %d %s, want 400 %s", body, got.Code, got.Body.String(), code)
		}
	}
	// A name that could collide with the key a decision is stored under, or
	// that no host would report, is refused.
	for _, name := range []string{"mysql%7Cother", "../etc/passwd", "a%20b"} {
		got := f.call(http.MethodPut, "/api/v1/resources/"+f.nodeID+"/services/"+name, `{}`)
		if got.Code == http.StatusOK {
			t.Fatalf("the service name %q was accepted", name)
		}
	}
	// A template instance is a service name a host really reports.
	if got := f.confirm("openvpn@server.service", `{"operatorStateful":"no"}`); got.Code != http.StatusOK {
		t.Fatalf("a template instance = %d %s", got.Code, got.Body.String())
	}
}

// The fleet list answers on the verdict an operator would act on: their
// correction where they made one.
func TestTheFleetListFiltersOnTheOperatorsCorrection(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(mysqlRow, sshRow)
	f.confirm("ssh.service", `{"operatorStateful":"yes","operatorDataPaths":["/etc/ssh"]}`)

	names := []string{}
	for _, item := range f.fleet("admin", "?stateful=yes").Items {
		names = append(names, item.Name)
	}
	if len(names) != 2 {
		t.Fatalf("stateful=yes = %v, want the discovered one and the corrected one", names)
	}
}

// Confirming a service is a change to a node, so it needs the grant for
// services on that node and not merely the one to read it.
func TestAConfirmationNeedsTheServicesUpdateGrant(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(mysqlRow)
	f.server.access.PutRole(access.Role{ID: "role-read", Name: "Read", Permissions: []access.Permission{{Resource: "services", Action: "read"}, {Resource: "resources", Action: "*"}}})
	f.server.access.PutBinding(access.Binding{ID: "b-read", SubjectID: "user-read", RoleID: "role-read", ScopeID: "scope-global"})
	got := f.as("user-read", http.MethodPut, "/api/v1/resources/"+f.nodeID+"/services/mysql.service", `{"operatorStateful":"yes"}`)
	if got.Code != http.StatusForbidden {
		t.Fatalf("a reader confirming = %d %s, want 403", got.Code, got.Body.String())
	}
	if _, confirmed := f.memory.ServiceDecision(f.nodeID, "mysql.service"); confirmed {
		t.Fatal("the refused confirmation was written")
	}
}

// A confirmed service's last-seen moment moves with every report that still
// carries it, so a service that goes away says when it was last there and not
// when somebody happened to confirm it.
func TestAConfirmedServicesLastSeenMomentMovesWithEachReport(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(mysqlRow)
	f.confirm("mysql.service", `{"operatorStateful":"yes"}`)
	confirmed, _ := f.memory.ServiceDecision(f.nodeID, "mysql.service")

	// A later report still carries it, so it has been seen since.
	f.report(mysqlRow)
	seenAgain := f.services()
	mysql, _ := seenAgain.byName("mysql.service")
	if mysql.LastSeenAt == nil || !mysql.LastSeenAt.After(confirmed.LastSeenAt) {
		t.Fatalf("after a second report last seen is %v, want later than %v", mysql.LastSeenAt, confirmed.LastSeenAt)
	}
	if mysql.FirstSeenAt == nil || !mysql.FirstSeenAt.Equal(confirmed.FirstSeenAt) {
		t.Fatalf("first seen moved from %v to %v", confirmed.FirstSeenAt, mysql.FirstSeenAt)
	}
	latest := *seenAgain.ObservedAt

	// Now it goes away: the moment it was last there is the second report's,
	// not the moment it was confirmed.
	f.report(sshRow)
	gone, _ := f.services().byName("mysql.service")
	if !gone.Missing || gone.LastSeenAt == nil || !gone.LastSeenAt.Equal(latest) {
		t.Fatalf("the vanished service was last seen %v, want %v", gone.LastSeenAt, latest)
	}
}

// The answer to a confirmation is the service as a read of it would return it,
// so a console need not read the node again to show what it just saved.
func TestAConfirmationAnswersWithTheWholeService(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(mysqlRow)
	got := f.confirm("mysql.service", `{"operatorStateful":"yes"}`)
	var saved domain.NodeService
	if err := json.Unmarshal(got.Body.Bytes(), &saved); err != nil || got.Code != http.StatusOK {
		t.Fatalf("confirm = %d %s", got.Code, got.Body.String())
	}
	read, _ := f.services().byName("mysql.service")
	if plainJSON(saved) != plainJSON(read) {
		t.Fatalf("the confirmation answered\n%s\nand a read gives\n%s", plainJSON(saved), plainJSON(read))
	}
}

// A container rides the same services list as a unit. It belongs in the
// services routes and must never reach the service-rule machinery: a rule
// naming one would look for "<name>.service", find nothing, and report it
// absent forever.
func TestAContainerIsNeverOfferedToAServiceRule(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(`{"name":"cron.service","load":"loaded","active":"active","sub":"running","kind":"unit","dataPaths":[]}`,
		`{"name":"postgres","load":"","active":"active","sub":"running","kind":"container","containerId":"c1","image":"postgres:16","dataPaths":[{"path":"/srv/pg","signal":"volume"}]}`)

	// The rule form offers units only.
	got := f.call(http.MethodGet, "/api/v1/alert-rules", "")
	var rules struct {
		ReportedServices []string `json:"reportedServices"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &rules); err != nil {
		t.Fatal(err)
	}
	if strings.Join(rules.ReportedServices, ",") != "cron" {
		t.Fatalf("the rule form offers %v, want the unit alone", rules.ReportedServices)
	}

	// And a rule that names a container anyway is not judged on the container
	// row: nothing in the services list makes "postgres.service" exist.
	f.call(http.MethodPost, "/api/v1/alert-rules", `{"name":"Postgres","kind":"service","units":["postgres"],"duration":"0s","severity":"critical","enabled":true}`)
	f.report(`{"name":"cron.service","load":"loaded","active":"active","sub":"running","kind":"unit","dataPaths":[]}`,
		`{"name":"postgres","load":"","active":"active","sub":"running","kind":"container","containerId":"c1","image":"postgres:16","dataPaths":[{"path":"/srv/pg","signal":"volume"}]}`)
	alerts := f.call(http.MethodGet, "/api/v1/alerts", "")
	var open struct{ Items []domain.Alert }
	if err := json.Unmarshal(alerts.Body.Bytes(), &open); err != nil {
		t.Fatal(err)
	}
	for _, alert := range open.Items {
		if alert.Unit == "postgres.service" && alert.Status == "firing" && alert.Summary != "postgres.service is absent" {
			t.Fatalf("a container was judged as a unit: %+v", alert)
		}
	}

	// The container is a service of the node all the same.
	postgres, ok := f.services().byName("postgres")
	if !ok || postgres.Kind != domain.ServiceContainer || postgres.StatefulCandidate != domain.StatefulYes {
		t.Fatalf("the container is not listed as a service: %+v", f.services().Items)
	}
}

// A runtime that lists a container without saying whether it runs leaves the
// state unknown. A container nothing was said about is not a stopped one.
func TestAContainerWithNoStateReadsAsUnknownAndNotStopped(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(`{"name":"ctr-listed","load":"","active":"","sub":"","kind":"container","containerId":"c2","dataPaths":[]}`)
	service, ok := f.services().byName("ctr-listed")
	if !ok || service.State != domain.ServiceStateUnknown {
		t.Fatalf("a container with no state reads %q, want unknown", service.State)
	}
	// A unit the node does not have is still absent: that much is known.
	f.report(`{"name":"gone.service","load":"not-found","active":"","sub":"","kind":"unit","dataPaths":[]}`)
	if gone, _ := f.services().byName("gone.service"); gone.State != domain.ServiceAbsent {
		t.Fatalf("a unit that is not installed reads %q, want absent", gone.State)
	}
}

// A list the agent cut short cannot be read as a node holding nothing
// stateful: what was dropped is unknown, not absent.
func TestATruncatedServiceListIsNotANodeHoldingNothing(t *testing.T) {
	f := newServiceModelFixture(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/inventory",
		strings.NewReader(`{"hostname":"node-01","services":[`+sshRow+`],"servicesTruncated":true}`))
	request.Header.Set("Authorization", "Bearer "+f.agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("inventory = %d %s", recorder.Code, recorder.Body.String())
	}
	if list := f.services(); !list.Truncated {
		t.Fatalf("a cut-short list does not say so: %+v", list)
	}
	// Across the fleet, a node whose list was cut is one that could not answer
	// in full, so "no stateful services here" is never read off it.
	if got := f.fleet("admin", "?stateful=yes"); got.Total != 0 || got.UnknownNodes != 1 {
		t.Fatalf("a cut-short list = %d rows and %d unknown nodes, want 0 and 1", got.Total, got.UnknownNodes)
	}
}

// A confirmed service a report still lists but no longer describes has not
// disappeared: it has left the agent's DR filter, usually because a grown host
// hit the describe cap. Calling that missing would tell an operator a running
// service is gone.
func TestAConfirmedServiceStillListedIsNotMissing(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(mysqlRow, sshRow)
	f.confirm("mysql.service", `{"operatorStateful":"yes"}`)
	seen, _ := f.memory.ServiceDecision(f.nodeID, "mysql.service")

	// The same unit is still listed, now with no detail, as a unit outside
	// the filter is reported.
	f.report(`{"name":"mysql.service","load":"loaded","active":"active","sub":"running","dataPaths":null}`, sshRow)
	mysql, ok := f.services().byName("mysql.service")
	if !ok {
		t.Fatalf("a confirmed service that lost its detail vanished: %+v", f.services().Items)
	}
	if mysql.Missing {
		t.Fatalf("a service the report still lists reads as missing: %+v", mysql)
	}
	if mysql.StatefulCandidate != domain.StatefulUnknown || mysql.StatefulReason != reasonServiceNotDescribed {
		t.Fatalf("an undescribed service = %q because %q, want unknown because %q", mysql.StatefulCandidate, mysql.StatefulReason, reasonServiceNotDescribed)
	}
	// It is still running and still confirmed, and it has still been seen.
	if mysql.State != domain.ServiceActive || !mysql.Confirmed {
		t.Fatalf("the undescribed service = %+v", mysql)
	}
	if mysql.LastSeenAt == nil || !mysql.LastSeenAt.After(seen.LastSeenAt) {
		t.Fatalf("a service still listed was last seen %v, want later than %v", mysql.LastSeenAt, seen.LastSeenAt)
	}
	// When the list was cut short, the reason says which cap did it.
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/inventory",
		strings.NewReader(`{"hostname":"node-01","services":[{"name":"mysql.service","load":"loaded","active":"active","sub":"running","dataPaths":null},`+sshRow+`],"servicesTruncated":true}`))
	request.Header.Set("Authorization", "Bearer "+f.agent.Credential)
	f.handler.ServeHTTP(httptest.NewRecorder(), request)
	if mysql, _ := f.services().byName("mysql.service"); mysql.StatefulReason != reasonServiceTruncated {
		t.Fatalf("an undescribed service in a cut-short list = %q, want %q", mysql.StatefulReason, reasonServiceTruncated)
	}
}

// TestAFleetListCountsEachNodesServicesOnce holds the line between a node and
// the things running on it. Every process, container and VM the inventory
// materializes carries the node's own AgentID, so a fleet walk that reads a
// service list off AgentID answers the node's whole list once per resource
// sharing the agent. On a real host with 38 processes this returned 1584 rows
// for 41 services and labelled them with process names.
func TestAFleetListCountsEachNodesServicesOnce(t *testing.T) {
	f := newServiceModelFixture(t)
	body := `{"hostname":"node-01","services":[` + mysqlRow + `,` + redisRow + `],` +
		`"processes":[{"pid":101,"name":"postgres"},{"pid":102,"name":"(sd-pam)"},{"pid":103,"name":"2.1.337"}],` +
		`"containers":[{"id":"abc123","name":"redis","image":"redis:7","state":"running"}]}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/inventory", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+f.agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("inventory = %d %s", recorder.Code, recorder.Body.String())
	}
	got := f.call(http.MethodGet, "/api/v1/services", "")
	if got.Code != http.StatusOK {
		t.Fatalf("services = %d %s", got.Code, got.Body.String())
	}
	var answer struct {
		Items []struct {
			NodeID   string `json:"nodeId"`
			NodeName string `json:"nodeName"`
			Name     string `json:"name"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Total != 2 {
		t.Fatalf("total = %d, want 2: one row per service of the one node, not one per resource sharing its agent", answer.Total)
	}
	for _, item := range answer.Items {
		if item.NodeID != f.nodeID {
			t.Fatalf("service %q is attributed to %q (%q), want the node %q", item.Name, item.NodeID, item.NodeName, f.nodeID)
		}
	}
}

// TestOnlyANodeHasAServiceList is the same boundary on the per-node route: a
// process is not a thing services run on, and answering with its node's list
// would say that the process runs them.
func TestOnlyANodeHasAServiceList(t *testing.T) {
	f := newServiceModelFixture(t)
	body := `{"hostname":"node-01","services":[` + mysqlRow + `],"processes":[{"pid":101,"name":"postgres"}]}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/inventory", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+f.agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	var listed struct {
		Items []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"items"`
	}
	if err := json.Unmarshal(f.call(http.MethodGet, "/api/v1/resources", "").Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	process := ""
	for _, item := range listed.Items {
		if item.Type == "process" {
			process = item.ID
		}
	}
	if process == "" {
		t.Fatal("the inventory materialized no process resource, so this proves nothing")
	}
	if got := f.call(http.MethodGet, "/api/v1/resources/"+process+"/services", ""); got.Code != http.StatusNotFound {
		t.Fatalf("a process answered its node's service list: %d %s", got.Code, got.Body.String())
	}
}

// TestConfirmingAServiceNeverCallsAListedOneMissing pins the confirm answer to
// what a read of the same node says. The console redraws the row from this
// reply, so a reply that says missing paints a running service red until the
// next refresh.
func TestConfirmingAServiceNeverCallsAListedOneMissing(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(mysqlRow, oneshotRow)
	got := f.call(http.MethodPut, "/api/v1/resources/"+f.nodeID+"/services/apparmor.service", `{"operatorStateful":"no"}`)
	if got.Code != http.StatusOK {
		t.Fatalf("confirm = %d %s", got.Code, got.Body.String())
	}
	var confirmed struct {
		Missing bool   `json:"missing"`
		Reason  string `json:"statefulReason"`
		State   string `json:"state"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &confirmed); err != nil {
		t.Fatal(err)
	}
	if confirmed.Missing {
		t.Fatalf("confirming a listed service answered missing: %s", got.Body.String())
	}
	if confirmed.Reason != "not-described" {
		t.Fatalf("statefulReason = %q, want not-described", confirmed.Reason)
	}
	if confirmed.State != "active" {
		t.Fatalf("state = %q, want active: it is still running, only what it holds is unknown", confirmed.State)
	}
}

// Rows for the one service a verdict derived from paths alone gets wrong: a
// packaged database, configured from its own file and started with no path in
// argv, so the agent found the program and no directory for it.
const (
	// Debian's mysqld under systemd: looked at, no path, and a database.
	packagedMysqlRow = `{"name":"mysqld.service","load":"loaded","active":"active","sub":"running","kind":"unit",` +
		`"database":"mysqld","dataPaths":[],"configPaths":[{"path":"/etc/mysql","signal":"configuration-directory"}]}`
	// The same in a container, whose only mount is the runtime's own volume.
	packagedMongoRow = `{"name":"mongo","load":"","active":"active","sub":"running","kind":"container","containerId":"abc999","image":"mongo:7",` +
		`"database":"mongod","dataPaths":[{"path":"mongodata","signal":"volume"}]}`
	// A container whose mounts the runtime would not list, running a database.
	lockedRedisRow = `{"name":"redis-locked","active":"active","sub":"running","kind":"container","containerId":"def111",` +
		`"database":"redis-server","dataPaths":null,"unreadable":"mounts"}`
)

// The question this page exists to answer is which services hold data, and a
// database is the answer it must never get wrong. A packaged mysqld names no
// data directory on its command line, so nothing discovered one: the service
// still holds data, and the verdict says so with a reason an operator can act
// on rather than reading as a service that writes nothing.
func TestADatabaseWithNoDataDirectoryHoldsDataAndSaysTheDirectoryIsUnknown(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(packagedMysqlRow, packagedMongoRow, lockedRedisRow, sshRow, mysqlRow)
	list := f.services()

	for _, want := range []struct{ service, database, reason string }{
		{"mysqld.service", "mysqld", reasonDatabaseDataUnknown},
		// The volume it is mounted on is still reported, and the reason carries
		// both: something was found, and it is not the database's directory.
		{"mongo", "mongod", "volume, " + reasonDatabaseDataUnknown},
		// Nothing could be read of this one at all, and it is still a database.
		{"redis-locked", "redis-server", reasonDatabaseDataUnknown},
	} {
		service, ok := list.byName(want.service)
		if !ok {
			t.Fatalf("%s is not listed: %+v", want.service, list.Items)
		}
		if service.StatefulCandidate != domain.StatefulYes {
			t.Errorf("%s = %q, want yes: a database holds data wherever that data is", want.service, service.StatefulCandidate)
		}
		if service.StatefulReason != want.reason {
			t.Errorf("%s is yes because %q, want %q", want.service, service.StatefulReason, want.reason)
		}
		if service.Database != want.database || !service.DatabaseDataUnknown {
			t.Errorf("%s database = %q (unknown directory %v), want %q and true", want.service, service.Database, service.DatabaseDataUnknown, want.database)
		}
	}
	// A container the runtime would not describe still says so, beside the
	// verdict the database settles.
	if locked, _ := list.byName("redis-locked"); locked.Unreadable != "mounts" {
		t.Errorf("the unreadable reason was dropped once the database settled the verdict: %+v", locked)
	}
	// A database whose directory is on its command line is unchanged: the
	// directory is the answer, and nothing says it is unknown.
	mysql, _ := list.byName("mysql.service")
	if mysql.StatefulReason != "database-data-directory, logs-directory" || mysql.DatabaseDataUnknown {
		t.Errorf("a database with its directory = %q (unknown %v)", mysql.StatefulReason, mysql.DatabaseDataUnknown)
	}
	// And a service that is not a database and writes nothing is still "no":
	// this is a verdict about databases, not a verdict about everything.
	if ssh, _ := list.byName("ssh.service"); ssh.StatefulCandidate != domain.StatefulNo || ssh.Database != "" || ssh.DatabaseDataUnknown {
		t.Errorf("ssh = %q, database %q: a service that writes nothing is no", ssh.StatefulCandidate, ssh.Database)
	}
}

// The verdict an operator filters on is the one the fleet list matches, so a
// database with no directory is in the list of what holds data.
func TestADatabaseWithNoDataDirectoryIsInTheStatefulFilter(t *testing.T) {
	f := newServiceModelFixture(t)
	f.report(packagedMysqlRow, sshRow)
	stateful := f.fleet("admin", "?stateful=yes")
	if len(stateful.Items) != 1 || stateful.Items[0].Name != "mysqld.service" {
		t.Fatalf("the stateful list is %+v, want the database alone", stateful.Items)
	}
	if none := f.fleet("admin", "?stateful=no"); len(none.Items) != 1 || none.Items[0].Name != "ssh.service" {
		t.Fatalf("the no list is %+v, want ssh alone", none.Items)
	}
}

// Every database the contract names is one this server reads as holding data.
// A program it does not know is a database reported as writing nothing, which
// is the one mistake this model exists to avoid, so the list is held to the
// contract rather than to this file.
func TestEveryDatabaseTheContractNamesHoldsData(t *testing.T) {
	contract := loadContract(t)
	if len(contract.DatabasePrograms) == 0 {
		t.Fatal("the contract names no database programs")
	}
	for _, program := range contract.DatabasePrograms {
		f := newServiceModelFixture(t)
		f.report(`{"name":"` + program + `.service","load":"loaded","active":"active","sub":"running","kind":"unit",` +
			`"database":"` + program + `","dataPaths":[]}`)
		service, ok := f.services().byName(program + ".service")
		if !ok || service.StatefulCandidate != domain.StatefulYes || !service.DatabaseDataUnknown {
			t.Errorf("%s = %q (unknown directory %v), want yes", program, service.StatefulCandidate, service.DatabaseDataUnknown)
		}
	}
}

// An agent older than service discovery sends no database field and no paths.
// Its services stay unknown with the reason that says to update the agent: a
// yes invented here would be a verdict nothing read.
func TestAnOlderAgentIsUnaffectedByTheDatabaseVerdict(t *testing.T) {
	f := newServiceModelFixture(t)
	old := f.enrol("node-03", `["inventory"]`)
	f.reportAs(old, `{"name":"mysqld.service","load":"loaded","active":"active","sub":"running"}`)
	list := f.servicesOf(old.Agent.NodeID)
	service, ok := list.byName("mysqld.service")
	if !ok || service.StatefulCandidate != domain.StatefulUnknown || service.StatefulReason != reasonAgentUpdate {
		t.Fatalf("an older agent's database = %q because %q, want unknown and %q", service.StatefulCandidate, service.StatefulReason, reasonAgentUpdate)
	}
	if service.Database != "" || service.DatabaseDataUnknown {
		t.Errorf("an older agent's service claims a database: %+v", service)
	}
}

// A container runtime that is installed and will not answer leaves the same
// empty list as a host with no runtime. The node says which of its runtimes
// could not be read, so the services section can say that instead of showing
// an ordinary list, and the fleet count calls the list partial.
func TestANodeWhoseContainersCouldNotBeReadSaysSoRatherThanListingNone(t *testing.T) {
	f := newServiceModelFixture(t)
	f.postInventory(`{"hostname":"node-01","containerRuntimesUnreadable":["docker","podman"],"services":[` + sshRow + `]}`)

	list := f.services()
	if strings.Join(list.ContainerRuntimesUnreadable, ",") != "docker,podman" {
		t.Fatalf("the node reports %v, want docker and podman", list.ContainerRuntimesUnreadable)
	}
	// The units it did read still read: this is not a node that said nothing.
	if list.Status != serviceStatusOK || len(list.Items) != 1 {
		t.Fatalf("list = %q with %d items", list.Status, len(list.Items))
	}
	// A list that cannot carry the containers is a partial list, and the fleet
	// count is what tells an operator reading it that it is.
	if fleet := f.fleet("admin", ""); fleet.UnknownNodes != 1 {
		t.Fatalf("unknownNodes = %d, want 1 for a node whose containers could not be read", fleet.UnknownNodes)
	}
	// A host with no runtime installed reports none, and nothing is partial.
	f.postInventory(`{"hostname":"node-01","services":[` + sshRow + `]}`)
	if list := f.services(); len(list.ContainerRuntimesUnreadable) != 0 {
		t.Fatalf("a host with no runtime reports %v", list.ContainerRuntimesUnreadable)
	}
	if fleet := f.fleet("admin", ""); fleet.UnknownNodes != 0 {
		t.Fatalf("unknownNodes = %d for a node that read everything", fleet.UnknownNodes)
	}
}
