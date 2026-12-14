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
)

// A process row as the agent reports it.
func processRow(name, command, args, state string) string {
	return `{"pid":1,"name":"` + name + `","state":"` + state + `","command":"` + command + `","args":` + args + `}`
}

var (
	mysqldRunning = `"processes":[` + processRow("mysqld", "/usr/sbin/mysqld", `["/usr/sbin/mysqld","--daemonize"]`, "S (sleeping)") + `]`
	mysqldZombie  = `"processes":[` + processRow("mysqld", "", `[]`, "Z (zombie)") + `,` + processRow("sshd", "/usr/sbin/sshd", `["/usr/sbin/sshd","-D"]`, "S (sleeping)") + `]`
	// The kernel cuts a process name to 15 bytes.
	agentRunning = `"processes":[` + processRow("cloudstack-agen", "/usr/bin/cloudstack-agent", `["/usr/bin/cloudstack-agent"]`, "S (sleeping)") + `]`
	javaRunning  = `"processes":[` + processRow("java", "/usr/bin/java", `["/usr/bin/java","-cp","/usr/share/cloudstack-management/lib/*","org.apache.cloudstack.ServerDaemon"]`, "S (sleeping)") + `]`
	javaOther    = `"processes":[` + processRow("java", "/usr/bin/java", `["/usr/bin/java","-jar","/opt/other.jar"]`, "S (sleeping)") + `]`
)

// targetKinds is, for each new kind, a rule and an inventory in which its
// target is there and one in which it is not.
var targetKinds = []struct {
	name, condition, target, present, absent string
}{
	{"process by name", `"kind":"process","processes":[{"name":"mysqld"}]`, "mysqld", mysqldRunning, mysqldZombie},
	{"process by file name", `"kind":"process","processes":[{"name":"cloudstack-agent"}]`, "cloudstack-agent", agentRunning, mysqldRunning},
	{"process by command", `"kind":"process","processes":[{"command":"java .*ServerDaemon"}]`, "/java .*ServerDaemon/", javaRunning, javaOther},
	{"tcp port", `"kind":"port","ports":[{"protocol":"tcp","port":3306}]`, "tcp/3306",
		`"listeners":[{"protocol":"tcp","address":"0.0.0.0","port":3306}]`, `"listeners":[{"protocol":"udp","address":"0.0.0.0","port":3306}]`},
	{"port on an address", `"kind":"port","ports":[{"protocol":"tcp","port":443,"address":"10.0.0.5"}]`, "tcp/10.0.0.5:443",
		`"listeners":[{"protocol":"tcp","address":"::","port":443}]`, `"listeners":[{"protocol":"tcp","address":"127.0.0.1","port":443}]`},
	{"udp port", `"kind":"port","ports":[{"protocol":"udp","port":53}]`, "udp/53",
		`"listeners":[{"protocol":"udp","address":"127.0.0.53","port":53}]`, `"listeners":[]`},
	{"mount", `"kind":"mount","mounts":["/var/lib/mysql"]`, "/var/lib/mysql",
		`"mounts":[{"path":"/","fstype":"ext4"},{"path":"/var/lib/mysql","fstype":"xfs"}]`, `"mounts":[{"path":"/","fstype":"ext4"}]`},
}

func TestATargetRuleFiresWhileItsTargetIsAbsentAndResolvesWhenItIsBack(t *testing.T) {
	for _, kind := range targetKinds {
		t.Run(kind.name, func(t *testing.T) {
			f := newServiceFixture(t)
			f.rule(`{"name":"Watch",` + kind.condition + `,"duration":"0s","severity":"critical","enabled":true}`)
			var rule struct{ Kind string }
			json.Unmarshal([]byte(`{`+kind.condition+`}`), &rule)
			absentSummary := rule.Kind + " " + kind.target + " is absent"
			firstID := ""
			for step, want := range []struct {
				inventory, status string
			}{
				{kind.present, ""},
				{kind.absent, "firing"},
				{kind.absent, "firing"},
				{kind.present, "resolved"},
			} {
				f.inventory(want.inventory)
				alerts := f.alerts()
				got := alerts[kind.target]
				if len(alerts) > 1 || got.Status != want.status {
					t.Fatalf("step %d: alerts %+v, want %q on %s", step, alerts, want.status, kind.target)
				}
				if want.status == "" {
					continue
				}
				if got.Summary != absentSummary || got.Severity != "critical" || got.ResourceID != f.agent.Agent.NodeID {
					t.Fatalf("step %d: %+v, want %q on the node", step, got, absentSummary)
				}
				if firstID == "" {
					firstID = got.ID
				} else if got.ID != firstID {
					t.Fatalf("step %d: a second alert %s for the same absence", step, got.ID)
				}
			}
		})
	}
}

func TestATargetRuleWaitsOutItsDuration(t *testing.T) {
	for _, kind := range targetKinds {
		t.Run(kind.name, func(t *testing.T) {
			f := newServiceFixture(t)
			f.rule(`{"name":"Watch",` + kind.condition + `,"duration":"5m","severity":"warning","enabled":true}`)
			seen := time.Now().UTC()
			f.inventory(kind.absent)
			f.heartbeatAt(seen.Add(4 * time.Minute))
			if got := f.alerts(); len(got) != 0 {
				t.Fatalf("absent 4 of 5 minutes: %+v", got)
			}
			f.heartbeatAt(seen.Add(5*time.Minute + time.Second))
			if got := f.alerts()[kind.target]; got.Status != "firing" || got.Severity != "warning" {
				t.Fatalf("absent past 5 minutes: %+v", got)
			}
		})
	}
}

func TestATargetRuleSkipsAnOfflineNode(t *testing.T) {
	for _, kind := range targetKinds {
		t.Run(kind.name, func(t *testing.T) {
			f := newServiceFixture(t)
			f.rule(`{"name":"Watch",` + kind.condition + `,"duration":"0s","severity":"critical","enabled":true}`)
			agent, _ := f.memory.Agent(f.agent.Agent.ID)
			agent.LastSeenAt = time.Now().UTC().Add(-time.Minute)
			f.memory.UpsertAgent(agent)
			f.inventory(kind.absent)
			if got := f.alerts(); len(got) != 0 {
				t.Fatalf("an offline node raised %+v", got)
			}
		})
	}
}

// An agent that sent no list, or a process table cut short, cannot say a
// target is gone.
func TestATargetRuleStaysQuietWhenTheInventoryCannotSay(t *testing.T) {
	for _, kind := range []struct{ name, condition, inventory string }{
		{"no listeners", `"kind":"port","ports":[{"protocol":"tcp","port":3306}]`, ``},
		{"listeners unreadable", `"kind":"port","ports":[{"protocol":"tcp","port":3306}]`, `"listeners":null`},
		{"no mounts", `"kind":"mount","mounts":["/data"]`, `"processes":[]`},
		{"no processes", `"kind":"process","processes":[{"name":"mysqld"}]`, ``},
		{"process table cut short", `"kind":"process","processes":[{"name":"mysqld"}]`, `"processesTruncated":true,` + mysqldZombie},
		{"listener list cut short", `"kind":"port","ports":[{"protocol":"tcp","port":3306}]`, `"listenersTruncated":true,"listeners":[{"protocol":"tcp","address":"0.0.0.0","port":22}]`},
		{"mount list cut short", `"kind":"mount","mounts":["/data"]`, `"mountsTruncated":true,"mounts":[{"path":"/"}]`},
		{"mount the agent cannot see", `"kind":"mount","mounts":["/home"]`, `"mountsHidden":["/home","/tmp"],"mounts":[{"path":"/"}]`},
		{"mount below one it cannot see", `"kind":"mount","mounts":["/home/nfs"]`, `"mountsHidden":["/home","/tmp"],"mounts":[{"path":"/"}]`},
	} {
		t.Run(kind.name, func(t *testing.T) {
			f := newServiceFixture(t)
			f.rule(`{"name":"Watch",` + kind.condition + `,"duration":"0s","severity":"critical","enabled":true}`)
			f.inventory(kind.inventory)
			if got := f.alerts(); len(got) != 0 {
				t.Fatalf("raised %+v", got)
			}
		})
	}
}

// A path beside a hidden one is still known: /homework is not under /home.
func TestAMountBesideAHiddenPathIsStillWatched(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(`{"name":"Watch","kind":"mount","mounts":["/homework"],"duration":"0s","severity":"critical","enabled":true}`)
	f.inventory(`"mountsHidden":["/home"],"mounts":[{"path":"/"}]`)
	if got := f.alerts()["/homework"]; got.Status != "firing" {
		t.Fatalf("alerts = %+v, want /homework firing", f.alerts())
	}
}

// An inventory past twice the collection cadence says nothing of now: the
// agent's reports stopped, or are refused while its heartbeats are not. No
// alert is raised on it, for service rules as for the others.
func TestATargetRuleWaitsForAFreshInventory(t *testing.T) {
	kinds := append([]struct{ name, condition, target, present, absent string }{
		{"service", `"kind":"service","units":["mysql"]`, "mysql.service", "", `"services":[{"name":"mysql.service","load":"loaded","active":"failed","sub":"failed"}]`},
	}, targetKinds...)
	for _, kind := range kinds {
		t.Run(kind.name, func(t *testing.T) {
			f := newServiceFixture(t)
			f.rule(`{"name":"Watch",` + kind.condition + `,"duration":"10m","severity":"critical","enabled":true}`)
			seen := time.Now().UTC()
			f.inventory(kind.absent)
			f.heartbeatAt(seen.Add(11 * time.Minute))
			if got := f.alerts(); len(got) != 0 {
				t.Fatalf("judged on an 11-minute-old inventory: %+v", got)
			}
		})
	}
}

// A socket on 0.0.0.0 answers on every IPv4 address and one on :: on every
// address; a socket on one address answers only there.
func TestAPortTargetOnAnAddressIsServedByAWildcardListener(t *testing.T) {
	for _, c := range []struct {
		target, listener string
		want             bool
	}{
		{"10.0.0.5", "0.0.0.0", true},
		{"10.0.0.5", "::", true},
		{"10.0.0.5", "::ffff:10.0.0.5", true},
		{"10.0.0.5", "10.0.0.5", true},
		{"10.0.0.5", "10.0.0.6", false},
		{"::1", "0.0.0.0", false},
		{"::1", "::", true},
	} {
		got, _ := observePorts([]domain.PortTarget{{Protocol: "tcp", Port: 443, Address: c.target}}, map[string]any{"listeners": []any{map[string]any{"protocol": "tcp", "address": c.listener, "port": json.Number("443")}}})
		if got[0].Healthy != c.want {
			t.Errorf("%s served by a listener on %s: %v, want %v", c.target, c.listener, got[0].Healthy, c.want)
		}
	}
}

func TestTargetRulesAreValidated(t *testing.T) {
	rule := func(kind domain.AlertRuleKind) domain.AlertRule {
		return domain.AlertRule{Name: "r", Kind: kind, Duration: "1m", Severity: "warning"}
	}
	process := func(targets ...domain.ProcessTarget) domain.AlertRule {
		r := rule(domain.RuleKindProcess)
		r.Processes = targets
		return r
	}
	port := func(targets ...domain.PortTarget) domain.AlertRule {
		r := rule(domain.RuleKindPort)
		r.Ports = targets
		return r
	}
	mount := func(paths ...string) domain.AlertRule {
		r := rule(domain.RuleKindMount)
		r.Mounts = paths
		return r
	}
	mixed := port(domain.PortTarget{Protocol: "tcp", Port: 80})
	mixed.Mounts = []string{"/data"}
	metric := mount("/data")
	metric.Metric, metric.Operator = "cpu", ">"
	for name, r := range map[string]domain.AlertRule{
		"process by name":    process(domain.ProcessTarget{Name: "mysqld"}),
		"process by command": process(domain.ProcessTarget{Command: `java .*cloudstack`}),
		"tcp port":           port(domain.PortTarget{Protocol: "tcp", Port: 3306}),
		"udp on an address":  port(domain.PortTarget{Protocol: "udp", Port: 53, Address: "::1"}),
		"mount":              mount("/", "/var/lib/mysql"),
	} {
		if err := validateAlertRule(r); err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}
	for name, r := range map[string]domain.AlertRule{
		"no process":            process(),
		"name and command":      process(domain.ProcessTarget{Name: "java", Command: "java"}),
		"neither":               process(domain.ProcessTarget{}),
		"a path for a name":     process(domain.ProcessTarget{Name: "/usr/sbin/mysqld"}),
		"a broken pattern":      process(domain.ProcessTarget{Command: "java ("}),
		"a process twice":       process(domain.ProcessTarget{Name: "mysqld"}, domain.ProcessTarget{Name: "mysqld"}),
		"sctp":                  port(domain.PortTarget{Protocol: "sctp", Port: 80}),
		"port 0":                port(domain.PortTarget{Protocol: "tcp", Port: 0}),
		"port 65536":            port(domain.PortTarget{Protocol: "tcp", Port: 65536}),
		"a host name":           port(domain.PortTarget{Protocol: "tcp", Port: 80, Address: "db.local"}),
		"a port twice":          port(domain.PortTarget{Protocol: "tcp", Port: 80}, domain.PortTarget{Protocol: "tcp", Port: 80}),
		"a relative mount":      mount("var/lib/mysql"),
		"a trailing slash":      mount("/var/lib/mysql/"),
		"no mount":              mount(),
		"another kind's target": mixed,
		"a metric condition":    metric,
	} {
		if err := validateAlertRule(r); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// The node detail lists every target its rules watch and what the latest
// inventory shows of it.
func TestANodeListsItsWatchedTargets(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(`{"name":"Database ports","kind":"port","ports":[{"protocol":"tcp","port":55432},{"protocol":"tcp","port":9999}],"duration":"0s","severity":"critical","enabled":true}`)
	f.rule(`{"name":"Data disk","kind":"mount","mounts":["/data"],"duration":"0s","severity":"warning","enabled":true}`)
	f.rule(`{"name":"Other nodes","kind":"process","processes":[{"name":"mysqld"}],"duration":"0s","severity":"warning","selector":{"role":"db"},"enabled":true}`)
	// A vm-state rule reads the node's guests, not its inventory, so it has no row here.
	f.rule(`{"name":"VM crashed","kind":"vm-state","duration":"0s","severity":"critical","enabled":true}`)
	f.inventory(`"listeners":[{"protocol":"tcp","address":"127.0.0.1","port":55432}]`)

	got := f.call(http.MethodGet, "/api/v1/resources/"+f.agent.Agent.NodeID+"/watches", "")
	var body struct {
		Items []struct {
			RuleName, Kind, Target, State, Summary string
			Healthy, Firing                        bool
		}
		ObservedAt *time.Time
	}
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil || got.Code != http.StatusOK {
		t.Fatalf("watches = %d %s", got.Code, got.Body.String())
	}
	if body.ObservedAt == nil || len(body.Items) != 3 {
		t.Fatalf("watches = %s, want the two ports and the mount rule", got.Body.String())
	}
	byTarget := map[string]string{}
	for _, item := range body.Items {
		byTarget[item.RuleName+" "+item.Target] = item.State + map[bool]string{true: " firing"}[item.Firing]
	}
	want := map[string]string{
		"Database ports tcp/55432": "present",
		"Database ports tcp/9999":  "absent firing",
		"Data disk ":               "unknown",
	}
	for key, state := range want {
		if byTarget[key] != state {
			t.Errorf("%s: %q, want %q (all: %v)", key, byTarget[key], state, byTarget)
		}
	}
}

// A stale inventory shows every rule's targets as unknown.
func TestANodesWatchesAreUnknownOnAStaleInventory(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(`{"name":"Database port","kind":"port","ports":[{"protocol":"tcp","port":3306}],"duration":"0s","severity":"critical","enabled":true}`)
	f.inventory(`"listeners":[{"protocol":"tcp","address":"0.0.0.0","port":3306}]`)
	inventory, _ := f.memory.Inventory(f.agent.Agent.ID)
	inventory.ObservedAt = inventory.ObservedAt.Add(-11 * time.Minute)
	f.memory.PutInventory(inventory)

	got := f.call(http.MethodGet, "/api/v1/resources/"+f.agent.Agent.NodeID+"/watches", "")
	var body struct {
		Items []struct{ RuleName, State string }
	}
	json.Unmarshal(got.Body.Bytes(), &body)
	if len(body.Items) != 1 || body.Items[0].State != "unknown" {
		t.Fatalf("watches = %s, want one unknown row", got.Body.String())
	}
}

// The watch list names rules, their severity and their targets, command
// patterns included, so it lists only the rules the caller may read.
func TestANodesWatchesListOnlyRulesTheCallerMayRead(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(`{"name":"Control plane","kind":"process","processes":[{"command":"java .*ServerDaemon"}],"duration":"0s","severity":"critical","enabled":true}`)
	f.inventory(javaRunning)
	f.memory.PutGroup(domain.Group{ID: "group-production", Name: "production", Type: "environment", Path: "production"})
	f.memory.PutMembership(domain.GroupMembership{ID: "membership-node", GroupID: "group-production", ResourceID: f.agent.Agent.NodeID})
	f.server.access.PutRole(access.Role{ID: "role-resources", Name: "resources", Permissions: []access.Permission{{Resource: "resources", Action: "read"}}})
	f.server.access.PutScope(access.Scope{ID: "scope-production", Name: "production", Paths: []string{"production"}})
	f.server.access.PutBinding(access.Binding{ID: "binding-viewer", SubjectID: "viewer", RoleID: "role-resources", ScopeID: "scope-production"})

	watches := func(subject string) string {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/resources/"+f.agent.Agent.NodeID+"/watches", nil)
		request.Header.Set("X-KloudView-Subject", subject)
		request.Header.Set("X-KloudView-Scope", "production")
		recorder := httptest.NewRecorder()
		f.handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s: watches = %d %s", subject, recorder.Code, recorder.Body.String())
		}
		return recorder.Body.String()
	}
	if got := watches("admin"); !strings.Contains(got, "ServerDaemon") {
		t.Fatalf("admin: %s, want the rule", got)
	}
	if got := watches("viewer"); strings.Contains(got, "Control plane") || strings.Contains(got, "ServerDaemon") {
		t.Fatalf("a caller without alert-rules:read saw %s", got)
	}
}

// The form offers what the caller's nodes actually run, listen on and mount.
func TestTheRuleFormIsToldWhichTargetsNodesHave(t *testing.T) {
	f := newServiceFixture(t)
	f.inventory(`"processes":[` + processRow("mysqld", "/usr/sbin/mysqld", `["/usr/sbin/mysqld"]`, "S") + `,` + processRow("kthreadd", "", `[]`, "S") + `],` +
		`"listeners":[{"protocol":"tcp","address":"0.0.0.0","port":443},{"protocol":"tcp","address":"::","port":443},{"protocol":"udp","address":"127.0.0.53","port":53}],` +
		`"mounts":[{"path":"/"},{"path":"/data"}]`)
	var body struct{ ReportedProcesses, ReportedPorts, ReportedMounts []string }
	if err := json.Unmarshal(f.call(http.MethodGet, "/api/v1/alert-rules", "").Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if got := [3]any{body.ReportedProcesses, body.ReportedPorts, body.ReportedMounts}; len(body.ReportedProcesses) != 1 || body.ReportedProcesses[0] != "mysqld" ||
		len(body.ReportedPorts) != 2 || body.ReportedPorts[0] != "tcp/443" || body.ReportedPorts[1] != "udp/53" ||
		len(body.ReportedMounts) != 2 || body.ReportedMounts[1] != "/data" {
		t.Fatalf("reported = %v", got)
	}
}
