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
	Items      []domain.NodeService `json:"items"`
	ObservedAt *time.Time           `json:"observedAt"`
	Reported   bool                 `json:"reported"`
	Listed     bool                 `json:"listed"`
	Stale      bool                 `json:"stale"`
	Truncated  bool                 `json:"truncated"`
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
	if !list.Reported || !list.Listed || list.Stale {
		t.Fatalf("list = reported %v listed %v stale %v, want a live report", list.Reported, list.Listed, list.Stale)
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
	if list.Reported {
		t.Fatal("an agent that reports no discovery reads as reporting it")
	}
	if !list.Listed || len(list.Items) != 2 {
		t.Fatalf("listed %v with %d items, want both services listed", list.Listed, len(list.Items))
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
	if list := f.services(); !list.Reported || !list.Listed || len(list.Items) != 0 {
		t.Fatalf("an empty list from a discovery agent = reported %v listed %v %d items", list.Reported, list.Listed, len(list.Items))
	}
	// A report with no services list at all is unknown, not empty: systemctl
	// was not read.
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/inventory", strings.NewReader(`{"hostname":"node-01"}`))
	request.Header.Set("Authorization", "Bearer "+f.agent.Credential)
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if list := f.services(); list.Listed {
		t.Fatalf("a report with no services list reads as listed: %+v", list)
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
	if !list.Stale || list.Listed || len(list.Items) != 0 {
		t.Fatalf("an 11-minute-old report = stale %v listed %v with %d items", list.Stale, list.Listed, len(list.Items))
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
