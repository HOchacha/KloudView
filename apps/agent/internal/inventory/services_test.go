package inventory

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// systemctl marks failed and not-found units with a leading glyph. Parsing it
// as the unit name shifts every column and loses the name of exactly the units
// an operator is looking for.
func TestParseServiceLineHandlesTheStatusGlyph(t *testing.T) {
	cases := []struct {
		line string
		want Service
	}{
		{"apparmor.service loaded active exited Load AppArmor profiles",
			Service{Name: "apparmor.service", Load: "loaded", Active: "active", Sub: "exited", Kind: ServiceKindUnit}},
		{"● auditd.service not-found inactive dead auditd.service",
			Service{Name: "auditd.service", Load: "not-found", Active: "inactive", Sub: "dead", Kind: ServiceKindUnit}},
		{"● nginx.service loaded failed failed A high performance web server",
			Service{Name: "nginx.service", Load: "loaded", Active: "failed", Sub: "failed", Kind: ServiceKindUnit}},
	}
	for _, test := range cases {
		got, ok := parseServiceLine(test.line)
		if !ok || !reflect.DeepEqual(got, test.want) {
			t.Errorf("parse(%q) = %+v (ok=%v), want %+v", test.line, got, ok, test.want)
		}
	}
	if _, ok := parseServiceLine("   "); ok {
		t.Error("a blank line produced a service")
	}
	if _, ok := parseServiceLine("only.service loaded"); ok {
		t.Error("a short line produced a service")
	}
}

// serviceContract is the half of docs/contracts/agent-server.json that names
// what a service report may say.
type serviceContract struct {
	Kinds             []string `json:"serviceKinds"`
	DataSignals       []string `json:"serviceDataSignals"`
	ConfigSignals     []string `json:"serviceConfigSignals"`
	UnreadableReasons []string `json:"serviceUnreadableReasons"`
	DatabasePrograms  []string `json:"serviceDatabasePrograms"`
	DatabaseDataFlags []string `json:"serviceDatabaseDataFlags"`
	Filter            struct {
		LoadState    string   `json:"loadState"`
		Transient    bool     `json:"transient"`
		ExcludeTypes []string `json:"excludeTypes"`
	} `json:"serviceDescribeFilter"`
	Limits struct {
		DescribedUnits int `json:"describedUnits"`
		DataPaths      int `json:"dataPaths"`
		ConfigPaths    int `json:"configPaths"`
		Relations      int `json:"relations"`
		PathChars      int `json:"pathChars"`
		NameChars      int `json:"nameChars"`
	} `json:"serviceLimits"`
}

// loadServiceContract walks up for the contract the way the client package's
// contract test does: the Docker builds run these tests with only their own
// module copied in, so a fixed relative path resolves differently there.
func loadServiceContract(t *testing.T) serviceContract {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	for range 8 {
		candidate := filepath.Join(dir, "docs", "contracts", "agent-server.json")
		if raw, err := os.ReadFile(candidate); err == nil {
			var contract serviceContract
			if err := json.Unmarshal(raw, &contract); err != nil {
				t.Fatalf("parse contract: %v", err)
			}
			return contract
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	// Never skip: an unfindable contract means the two sides are unchecked.
	t.Fatal("docs/contracts/agent-server.json not found; the service vocabulary is unverified")
	return serviceContract{}
}

// Every kind, signal and reason this agent can put on a service is one the
// contract names, and every one the contract names is one this agent can
// produce. A string outside the contract is a field the server was never
// tested to accept, and a string the contract names and nothing emits hides a
// missed rollout.
func TestServiceVocabularyMatchesTheContract(t *testing.T) {
	contract := loadServiceContract(t)
	kinds := make([]string, 0, len(serviceKinds))
	for _, kind := range serviceKinds {
		kinds = append(kinds, string(kind))
	}
	reasons := make([]string, 0, len(unreadableReasons))
	for _, reason := range unreadableReasons {
		reasons = append(reasons, string(reason))
	}
	signals := func(list []PathSignal) []string {
		out := make([]string, 0, len(list))
		for _, signal := range list {
			out = append(out, string(signal))
		}
		return out
	}
	for _, pair := range []struct {
		what           string
		mine, document []string
	}{
		{"serviceKinds", kinds, contract.Kinds},
		{"serviceDataSignals", signals(dataSignals), contract.DataSignals},
		{"serviceConfigSignals", signals(configSignals), contract.ConfigSignals},
		{"serviceUnreadableReasons", reasons, contract.UnreadableReasons},
	} {
		mine, document := slices.Sorted(slices.Values(pair.mine)), slices.Sorted(slices.Values(pair.document))
		if !reflect.DeepEqual(mine, document) {
			t.Errorf("%s: the agent has %v, the contract has %v", pair.what, mine, document)
		}
	}
}

// A service an older agent reported carries the four columns and nothing else,
// and the server's service rules read exactly those. Renaming or re-meaning
// one of them breaks every rule silently.
func TestAServiceWithoutDiscoveryKeepsTheOriginalShape(t *testing.T) {
	encoded, err := json.Marshal(Service{Name: "nginx.service", Load: "loaded", Active: "active", Sub: "running"})
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err := json.Unmarshal(encoded, &row); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{"name": "nginx.service", "load": "loaded", "active": "active", "sub": "running"} {
		if row[key] != want {
			t.Errorf("%q = %v, want %v", key, row[key], want)
		}
	}
	// Nil is "the agent did not look", and it has to survive the round trip as
	// null rather than be dropped: the server tells it from an empty list.
	for _, key := range []string{"dataPaths", "configPaths"} {
		value, present := row[key]
		if !present || value != nil {
			t.Errorf("%q = %v (present %v), want a null", key, value, present)
		}
	}
}

// fakeRunner answers discovery's systemctl calls from fixture output and
// keeps every argument list it was given, so a test can assert what was
// asked for as well as what came back.
type fakeRunner struct {
	listUnits  string
	show       string
	containers map[string]string
	calls      [][]string
}

func (f *fakeRunner) run(name string, args ...string) string {
	f.calls = append(f.calls, append([]string{name}, args...))
	if len(args) == 0 {
		return ""
	}
	if args[0] == "ps" {
		return f.containers[name]
	}
	if name != "systemctl" {
		return ""
	}
	switch args[0] {
	case "list-units":
		return f.listUnits
	case "show":
		return f.show
	}
	return ""
}

// unitLine is one list-units row in the four columns the command prints.
func unitLine(name, load, active, sub string) string {
	return name + " " + load + " " + active + " " + sub + " a description with spaces\n"
}

// byName indexes a report so a test can name the service it is asserting on.
func byName(services []Service) map[string]Service {
	out := map[string]Service{}
	for _, service := range services {
		out[service.Name] = service
	}
	return out
}

const discoveryShowFixture = `Id=fwupd.service
LoadState=loaded
Transient=no
Type=dbus
StateDirectory=fwupd
LogsDirectory=
WorkingDirectory=
ReadWritePaths=-/boot/efi -/sys/firmware/efi/efivars
ConfigurationDirectory=fwupd
FragmentPath=/usr/lib/systemd/system/fwupd.service
Requires=sysinit.target dbus.socket
RequiresMountsFor=/var/lib/fwupd

Type=simple
WorkingDirectory=/srv/app
ReadWritePaths=/srv/app/data -/srv/app/cache
Id=app.service
LoadState=loaded
Transient=no
StateDirectory=
ConfigurationDirectory=
FragmentPath=/etc/systemd/system/app.service
Requires=network-online.target

Id=plain.service
LoadState=loaded
Transient=no
Type=simple
StateDirectory=
LogsDirectory=
WorkingDirectory=
ReadWritePaths=
ConfigurationDirectory=
FragmentPath=/usr/lib/systemd/system/plain.service
`

// A unit's state and config directories, its working directory and the paths
// it may write are what an operator planning recovery reads first, and each
// carries the signal that found it because a StateDirectory= is near certain
// where a writable path is a sandbox rule that may hold nothing.
func TestUnitDiscoveryReadsPathsWithTheirSignal(t *testing.T) {
	runner := &fakeRunner{
		listUnits: unitLine("fwupd.service", "loaded", "active", "running") +
			unitLine("app.service", "loaded", "active", "running") +
			unitLine("plain.service", "loaded", "inactive", "dead"),
		show: discoveryShowFixture,
	}
	services, truncated := discoverServices(runner.run, nil, nil)
	if truncated {
		t.Fatal("three services reported as truncated")
	}
	got := byName(services)

	// StateDirectory=fwupd is a name, not a path: systemd puts it under
	// /var/lib, and reporting "fwupd" would send an operator nowhere.
	wantData := []ServicePath{
		{Path: "/var/lib/fwupd", Signal: SignalStateDirectory},
		{Path: "/boot/efi", Signal: SignalWritablePath},
		{Path: "/sys/firmware/efi/efivars", Signal: SignalWritablePath},
	}
	wantConfig := []ServicePath{
		{Path: "/etc/fwupd", Signal: SignalConfigurationDirectory},
		{Path: "/usr/lib/systemd/system/fwupd.service", Signal: SignalUnitFile},
	}
	if !reflect.DeepEqual(got["fwupd.service"].DataPaths, wantData) {
		t.Errorf("fwupd data paths = %+v, want %+v", got["fwupd.service"].DataPaths, wantData)
	}
	if !reflect.DeepEqual(got["fwupd.service"].ConfigPaths, wantConfig) {
		t.Errorf("fwupd config paths = %+v, want %+v", got["fwupd.service"].ConfigPaths, wantConfig)
	}
	if want := []string{"sysinit.target", "dbus.socket"}; !reflect.DeepEqual(got["fwupd.service"].DependsOn, want) {
		t.Errorf("fwupd depends on %v, want %v", got["fwupd.service"].DependsOn, want)
	}
	if want := []string{"/var/lib/fwupd"}; !reflect.DeepEqual(got["fwupd.service"].NeedsMounts, want) {
		t.Errorf("fwupd needs mounts %v, want %v", got["fwupd.service"].NeedsMounts, want)
	}

	// A record's properties come in no fixed order, and the - marking a path
	// as ignore-if-absent is a marker rather than part of it.
	wantApp := []ServicePath{
		{Path: "/srv/app", Signal: SignalWorkingDirectory},
		{Path: "/srv/app/data", Signal: SignalWritablePath},
		{Path: "/srv/app/cache", Signal: SignalWritablePath},
	}
	if !reflect.DeepEqual(got["app.service"].DataPaths, wantApp) {
		t.Errorf("app data paths = %+v, want %+v", got["app.service"].DataPaths, wantApp)
	}

	// A unit with no data directory of any kind was looked at and found to
	// have none, which is not the same as not having been looked at.
	plain := got["plain.service"]
	if plain.DataPaths == nil || len(plain.DataPaths) != 0 {
		t.Errorf("plain data paths = %+v, want an empty list", plain.DataPaths)
	}
	if want := []ServicePath{{Path: "/usr/lib/systemd/system/plain.service", Signal: SignalUnitFile}}; !reflect.DeepEqual(plain.ConfigPaths, want) {
		t.Errorf("plain config paths = %+v, want %+v", plain.ConfigPaths, want)
	}
	if plain.Unreadable != "" || plain.Truncated {
		t.Errorf("plain = %+v, want neither unreadable nor truncated", plain)
	}
}

// The filter decides which units are treated as services worth recovering,
// never which units are reported. Every unit list-units printed keeps its row
// and its four columns: a unit missing from the list reads to the server's
// service rules as a unit that is not installed, so dropping an active
// oneshot such as apparmor.service -- healthy and quiet today, and there are
// 37 of them on one developer host -- would make its rule fire with
// "apparmor.service is absent". This test exists because that regression
// nearly shipped.
func TestEveryUnitStaysInTheServicesListEvenWhenItIsNotADRService(t *testing.T) {
	runner := &fakeRunner{
		listUnits: unitLine("absent.service", "not-found", "inactive", "dead") +
			unitLine("boot.service", "loaded", "inactive", "dead") +
			unitLine("migrate.service", "loaded", "active", "exited") +
			unitLine("run-r1234.service", "loaded", "active", "running") +
			unitLine("kept.service", "loaded", "active", "running"),
		show: `Id=boot.service
LoadState=loaded
Transient=no
Type=oneshot
StateDirectory=boot
FragmentPath=/usr/lib/systemd/system/boot.service

Id=migrate.service
LoadState=loaded
Transient=no
Type=oneshot
StateDirectory=migrate
FragmentPath=/usr/lib/systemd/system/migrate.service

Id=run-r1234.service
LoadState=loaded
Transient=yes
Type=simple
StateDirectory=transient

Id=kept.service
LoadState=loaded
Transient=no
Type=notify
StateDirectory=kept
FragmentPath=/usr/lib/systemd/system/kept.service
`,
	}
	services, _ := discoverServices(runner.run, nil, nil)
	if len(services) != 5 {
		t.Fatalf("reported %d services, want all 5 rows: %+v", len(services), services)
	}
	got := byName(services)
	if row := got["absent.service"]; row.Load != "not-found" || row.Active != "inactive" || row.Sub != "dead" {
		t.Errorf("the not-found unit's columns changed: %+v", row)
	}
	for _, name := range []string{"absent.service", "boot.service", "migrate.service", "run-r1234.service"} {
		if row := got[name]; row.DataPaths != nil {
			t.Errorf("%s was described: data paths = %+v, want nil", name, row.DataPaths)
		}
	}
	if want := []ServicePath{{Path: "/var/lib/kept", Signal: SignalStateDirectory}}; !reflect.DeepEqual(got["kept.service"].DataPaths, want) {
		t.Errorf("kept data paths = %+v, want %+v", got["kept.service"].DataPaths, want)
	}
	// A unit the filter passed over is not unreadable: nothing failed.
	if reason := got["boot.service"].Unreadable; reason != "" {
		t.Errorf("the oneshot reads unreadable %q", reason)
	}
	// systemctl is never asked about a unit it could not load.
	for _, call := range runner.calls {
		if len(call) > 1 && call[1] == "show" && slices.Contains(call, "absent.service") {
			t.Error("systemctl show was asked about a not-found unit")
		}
	}
}

// A unit whose properties systemctl show returned no record for reads as
// unreadable with nil paths, so the server says unknown rather than reporting
// a service that holds nothing.
func TestAUnitWithNoPropertyRecordIsUnreadableRatherThanEmpty(t *testing.T) {
	runner := &fakeRunner{
		listUnits: unitLine("refused.service", "loaded", "active", "running") +
			unitLine("kept.service", "loaded", "active", "running"),
		show: `Id=kept.service
LoadState=loaded
Transient=no
Type=simple
FragmentPath=/usr/lib/systemd/system/kept.service
`,
	}
	got := byName(mustDiscover(t, runner))
	refused := got["refused.service"]
	if refused.Unreadable != UnreadableProperties {
		t.Errorf("unreadable = %q, want %q", refused.Unreadable, UnreadableProperties)
	}
	if refused.DataPaths != nil || refused.ConfigPaths != nil {
		t.Errorf("paths = %+v / %+v, want nil", refused.DataPaths, refused.ConfigPaths)
	}
	// The four columns still arrive, so a rule on the unit still judges it.
	if refused.Active != "active" || refused.Sub != "running" {
		t.Errorf("columns changed: %+v", refused)
	}
	if got["kept.service"].Unreadable != "" {
		t.Errorf("the unit with a record reads unreadable: %+v", got["kept.service"])
	}
}

// Past the cap the report says so rather than looking complete. The list
// itself still carries every unit: the cap bounds what the agent asks
// systemctl about, because asking is what costs, and a shorter list would
// make rules on the units that did not fit fire.
func TestServiceTruncationIsReported(t *testing.T) {
	var units, show strings.Builder
	for i := range serviceLimit + 10 {
		name := fmt.Sprintf("unit%03d.service", i)
		units.WriteString(unitLine(name, "loaded", "active", "running"))
		fmt.Fprintf(&show, "Id=%s\nLoadState=loaded\nTransient=no\nType=simple\nStateDirectory=%s\n\n", name, name)
	}
	services, truncated := discoverServices((&fakeRunner{listUnits: units.String(), show: show.String()}).run, nil, nil)
	if len(services) != serviceLimit+10 || !truncated {
		t.Fatalf("services = %d (truncated %v), want all %d rows and truncated", len(services), truncated, serviceLimit+10)
	}
	described := 0
	for _, service := range services {
		if service.DataPaths != nil {
			described++
		}
	}
	if described != serviceLimit {
		t.Fatalf("described %d services, want %d", described, serviceLimit)
	}

	// A single service past its own path cap says so on its own row, so the
	// rest of the report stays trustworthy.
	writable := make([]string, 0, serviceDataPathLimit+5)
	for i := range serviceDataPathLimit + 5 {
		writable = append(writable, fmt.Sprintf("/srv/data%02d", i))
	}
	one := &fakeRunner{
		listUnits: unitLine("wide.service", "loaded", "active", "running"),
		show: "Id=wide.service\nLoadState=loaded\nTransient=no\nType=simple\nReadWritePaths=" +
			strings.Join(writable, " ") + "\n",
	}
	wide := byName(mustDiscover(t, one))["wide.service"]
	if len(wide.DataPaths) != serviceDataPathLimit || !wide.Truncated {
		t.Fatalf("data paths = %d (truncated %v), want %d and truncated", len(wide.DataPaths), wide.Truncated, serviceDataPathLimit)
	}
}

func mustDiscover(t *testing.T, runner *fakeRunner) []Service {
	t.Helper()
	services, _ := discoverServices(runner.run, nil, nil)
	return services
}

// The property allowlist is the security property itself, not a filter after
// the fact. A unit's command line and its environment are where passwords
// live, so discovery never asks systemd for them, and a reader can see that
// from the request alone. This pins both the list and the command built from
// it, because an allowlist nothing checks is a comment.
func TestDiscoveryNeverAsksForACommandLineOrAnEnvironment(t *testing.T) {
	forbidden := []string{
		"Environment", "EnvironmentFile", "PassEnvironment", "UnsetEnvironment",
		"ExecStart", "ExecStartPre", "ExecStartPost", "ExecStop", "ExecReload",
		"ExecCondition", "ExecStopPost",
	}
	for _, property := range forbidden {
		if slices.Contains(unitProperties, property) {
			t.Errorf("the allowlist asks for %s, which carries a command line or an environment value", property)
		}
	}
	runner := &fakeRunner{listUnits: unitLine("app.service", "loaded", "active", "running")}
	discoverServices(runner.run, nil, nil)
	asked := []string{}
	for _, call := range runner.calls {
		for i, argument := range call {
			if argument == "-p" && i+1 < len(call) {
				asked = append(asked, call[i+1])
			}
		}
	}
	if len(asked) == 0 {
		t.Fatal("no properties were asked for at all")
	}
	for _, property := range asked {
		if !slices.Contains(unitProperties, property) {
			t.Errorf("systemctl was asked for %q, which is not in the allowlist", property)
		}
	}
}

// A socket unit names the port its service listens on, which is the one
// health check an operator can accept without being told it. It is reported
// only where the answer is unambiguous, because a guessed port sends somebody
// to check the wrong thing during a recovery.
func TestAListenPortIsReportedOnlyWhereOneSocketTiesToTheService(t *testing.T) {
	runner := &fakeRunner{
		listUnits: unitLine("app.service", "loaded", "active", "running") +
			unitLine("bus.service", "loaded", "active", "running") +
			unitLine("web.service", "loaded", "active", "running") +
			unitLine("shared.service", "loaded", "active", "running"),
		show: `Id=app.service
LoadState=loaded
Transient=no
Type=simple

Id=bus.service
LoadState=loaded
Transient=no
Type=simple

Id=web.service
LoadState=loaded
Transient=no
Type=simple

Id=shared.service
LoadState=loaded
Transient=no
Type=simple

Id=app.socket
Listen=0.0.0.0:8080 (Stream)
Listen=[::]:8080 (Stream)
Triggers=app.service

Id=bus.socket
Listen=/run/bus/socket (Stream)
Triggers=bus.service

Id=web.socket
Listen=0.0.0.0:443 (Stream)
Triggers=web.service

Id=web-legacy.socket
Listen=0.0.0.0:80 (Stream)
Triggers=web.service

Id=shared.socket
Listen=0.0.0.0:9000 (Stream)
Triggers=shared.service other.service
`,
	}
	got := byName(mustDiscover(t, runner))
	// One port on two addresses is still one port.
	if got["app.service"].ListenPort != 8080 {
		t.Errorf("app listen port = %d, want 8080", got["app.service"].ListenPort)
	}
	// A Unix socket has no port, two sockets on different ports do not agree
	// on one, and a socket that activates two services names neither.
	for _, name := range []string{"bus.service", "web.service", "shared.service"} {
		if port := got[name].ListenPort; port != 0 {
			t.Errorf("%s listen port = %d, want none", name, port)
		}
	}
	// A socket unit is not itself a service and gets no row of its own.
	if _, present := got["app.socket"]; present {
		t.Error("a socket unit was reported as a service")
	}
}

// A container is a service too, and what it writes is what is mounted into
// it. A bind mount's source is a host path an operator can protect where a
// named volume is the runtime's own storage, so the two cannot share one
// signal: the recovery they imply is different.
func TestAContainerReportsItsBindMountsAndVolumesApart(t *testing.T) {
	running := []Container{
		{ID: "aaa111", Name: "db", Image: "postgres:16", State: "running", Runtime: "docker"},
		{ID: "bbb222", Name: "cache", Image: "redis:7", State: "exited", Runtime: "docker"},
	}
	runner := &fakeRunner{containers: map[string]string{
		"docker": "aaa111\t/srv/pgdata,pgwal,/etc/postgres/conf.d\nbbb222\t\n",
	}}
	got := byName(mustDiscoverWith(t, runner, running))

	db := got["db"]
	want := []ServicePath{
		{Path: "/srv/pgdata", Signal: SignalBindMount},
		{Path: "pgwal", Signal: SignalVolume},
		{Path: "/etc/postgres/conf.d", Signal: SignalBindMount},
	}
	if !reflect.DeepEqual(db.DataPaths, want) {
		t.Errorf("db data paths = %+v, want %+v", db.DataPaths, want)
	}
	if db.Kind != ServiceKindContainer || db.ContainerID != "aaa111" || db.Image != "postgres:16" {
		t.Errorf("db = %+v, want a container row carrying its id and image", db)
	}
	// The columns the console and the rules read still say something true.
	if db.Active != "active" || db.Sub != "running" || db.Load != "" {
		t.Errorf("db columns = %q/%q/%q, want active/running and no load state", db.Load, db.Active, db.Sub)
	}
	if cache := got["cache"]; cache.Active != "inactive" || cache.Sub != "exited" {
		t.Errorf("cache columns = %q/%q, want inactive/exited", cache.Active, cache.Sub)
	}
	// A container the runtime listed with no mounts was looked at.
	if cache := got["cache"]; cache.DataPaths == nil || len(cache.DataPaths) != 0 || cache.Unreadable != "" {
		t.Errorf("cache = %+v, want an empty path list and no unreadable reason", cache)
	}
	// One extra call per runtime, not one per container: a node runs hundreds.
	asked := 0
	for _, call := range runner.calls {
		if len(call) > 1 && call[1] == "ps" {
			asked++
		}
	}
	if asked != 1 {
		t.Errorf("the mounts call ran %d times for one runtime, want once", asked)
	}
}

// A runtime that does not know .Mounts fails only the second call, so its
// containers are still reported and only their paths read as unreadable. The
// alternative is a container vanishing from a recovery inventory because one
// format string was unsupported.
func TestAContainerWithoutReadableMountsIsStillReported(t *testing.T) {
	running := []Container{
		{ID: "ccc333", Name: "legacy", Image: "app:1", State: "running", Runtime: "nerdctl"},
		{ID: "ddd444", Name: "discovered-one", State: "discovered", Runtime: "containerd"},
	}
	// nerdctl answered nothing at all, as a runtime refusing the format does.
	got := byName(mustDiscoverWith(t, &fakeRunner{}, running))
	for _, name := range []string{"legacy", "discovered-one"} {
		row := got[name]
		if row.Unreadable != UnreadableMounts {
			t.Errorf("%s unreadable = %q, want %q", name, row.Unreadable, UnreadableMounts)
		}
		if row.DataPaths != nil {
			t.Errorf("%s data paths = %+v, want nil", name, row.DataPaths)
		}
		if row.Kind != ServiceKindContainer {
			t.Errorf("%s was dropped or re-kinded: %+v", name, row)
		}
	}
	// containerd lists containers rather than tasks, so whether this one runs
	// was never read, and the row says so instead of claiming it is stopped.
	if row := got["discovered-one"]; row.Active != "" || row.Sub != "discovered" {
		t.Errorf("the ctr-listed container claims a state: %q/%q", row.Active, row.Sub)
	}
}

// A container named like a unit would overwrite that unit in the server's
// name-keyed view and leave a service rule judging the container instead.
func TestAContainerDoesNotShadowAUnitOfTheSameName(t *testing.T) {
	runner := &fakeRunner{
		listUnits: unitLine("postgres.service", "loaded", "active", "running"),
		show:      "Id=postgres.service\nLoadState=loaded\nTransient=no\nType=notify\nStateDirectory=postgres\n",
		containers: map[string]string{
			"docker": "eee555\t/srv/other\n",
		},
	}
	running := []Container{{ID: "eee555", Name: "postgres.service", Image: "postgres:16", State: "running", Runtime: "docker"}}
	services, _ := discoverServices(runner.run, nil, running)
	rows := 0
	for _, service := range services {
		if service.Name == "postgres.service" {
			rows++
			if service.Kind != ServiceKindUnit {
				t.Errorf("the container took the unit's row: %+v", service)
			}
		}
	}
	if rows != 1 {
		t.Fatalf("postgres.service has %d rows, want 1", rows)
	}
}

func mustDiscoverWith(t *testing.T, runner *fakeRunner, running []Container) []Service {
	t.Helper()
	services, _ := discoverServices(runner.run, nil, running)
	return services
}

// Requires= is read as the units a recovery plan brings up first, so the
// scaffolding every unit carries is dropped once here rather than by every
// consumer. A specific mount is kept: a service that requires one particular
// filesystem is exactly what the plan is for. RequiresMountsFor is the
// meaningful list and is never filtered.
func TestDependenciesDropScaffoldingAndKeepRealUnits(t *testing.T) {
	runner := &fakeRunner{
		listUnits: unitLine("app.service", "loaded", "active", "running"),
		show: `Id=app.service
LoadState=loaded
Transient=no
Type=simple
Requires=system.slice -.mount sysinit.target postgres.service app.socket srv-data.mount machine.slice
RequiresMountsFor=/srv/data /var/tmp
`,
	}
	app := byName(mustDiscover(t, runner))["app.service"]
	want := []string{"sysinit.target", "postgres.service", "app.socket", "srv-data.mount"}
	if !reflect.DeepEqual(app.DependsOn, want) {
		t.Errorf("depends on %v, want %v", app.DependsOn, want)
	}
	if want := []string{"/srv/data", "/var/tmp"}; !reflect.DeepEqual(app.NeedsMounts, want) {
		t.Errorf("needs mounts %v, want %v", app.NeedsMounts, want)
	}
}

// A database keeps the one directory that matters where its own arguments
// say, and the process table already knows which unit or container each
// process runs under, so the directory lands on the right service without a
// second scan of /proc or a guess.
func TestADatabaseDataDirectoryIsAttributedToItsOwnService(t *testing.T) {
	full := "d4a3340c5323d2dcc21cb2326595b9cfdacc9b83a9ff8d2c90b1abc653d08d12"
	procs := []Process{
		{PID: 10, Name: "postgres", Args: []string{"/usr/lib/postgresql/16/bin/postgres", "-D", "/srv/pgdata"}, Unit: "postgresql.service"},
		// A runtime reports a short id where the cgroup carries the full one.
		{PID: 20, Name: "redis-server", Args: []string{"redis-server", "--dir", "/data"}, ContainerID: full},
		{PID: 30, Name: "mysqld", Args: []string{"mysqld", "--datadir=/var/lib/mysql"}, Unit: "mysql.service"},
		{PID: 40, Name: "mariadbd", Args: []string{"mariadbd", "-D/var/lib/mariadb"}, Unit: "mariadb.service"},
		// Not a database, and a unit nobody should attribute anything to.
		{PID: 50, Name: "bash", Args: []string{"bash", "-D", "/not/a/database"}, Unit: "shell.service"},
	}
	runner := &fakeRunner{
		listUnits: unitLine("postgresql.service", "loaded", "active", "running") +
			unitLine("mysql.service", "loaded", "active", "running") +
			unitLine("mariadb.service", "loaded", "active", "running") +
			unitLine("shell.service", "loaded", "active", "running"),
		show: `Id=postgresql.service
LoadState=loaded
Transient=no
Type=notify

Id=mysql.service
LoadState=loaded
Transient=no
Type=notify

Id=mariadb.service
LoadState=loaded
Transient=no
Type=notify

Id=shell.service
LoadState=loaded
Transient=no
Type=simple
`,
		containers: map[string]string{"docker": full[:12] + "\tredisdata\n"},
	}
	running := []Container{{ID: full[:12], Name: "redis", Image: "redis:7", State: "running", Runtime: "docker"}}
	services, _ := discoverServices(runner.run, procs, running)
	got := byName(services)

	for _, want := range []struct {
		service, directory string
	}{
		{"postgresql.service", "/srv/pgdata"},
		{"mysql.service", "/var/lib/mysql"},
		{"mariadb.service", "/var/lib/mariadb"},
	} {
		path := []ServicePath{{Path: want.directory, Signal: SignalDatabaseDataDirectory}}
		if !reflect.DeepEqual(got[want.service].DataPaths, path) {
			t.Errorf("%s data paths = %+v, want %+v", want.service, got[want.service].DataPaths, path)
		}
	}
	// The container's own volume and the directory its process names are both
	// what the service writes, and they arrive from different signals.
	wantRedis := []ServicePath{
		{Path: "redisdata", Signal: SignalVolume},
		{Path: "/data", Signal: SignalDatabaseDataDirectory},
	}
	if !reflect.DeepEqual(got["redis"].DataPaths, wantRedis) {
		t.Errorf("redis data paths = %+v, want %+v", got["redis"].DataPaths, wantRedis)
	}
	// A -D on something that is not a database is not a data directory.
	if paths := got["shell.service"].DataPaths; len(paths) != 0 {
		t.Errorf("shell.service data paths = %+v, want none", paths)
	}
}

// Nothing in a report is a secret, and this is the test that says so. The
// fixture is a worst case: a password in EnvironmentFile=, another in
// ExecStart=, and a --requirepass in a database's own arguments, with the
// data directory discovery does want sitting right beside it. The guarantee
// is that discovery never asks systemd for those properties and copies only
// the value of an allowlisted flag out of argv, so no filter has to catch
// anything. Modelled on TestMountsCarryNoSource.
func TestAServiceReportCarriesNoSecret(t *testing.T) {
	runner := &fakeRunner{
		listUnits: unitLine("app.service", "loaded", "active", "running") +
			unitLine("redis.service", "loaded", "active", "running"),
		show: `Id=app.service
LoadState=loaded
Transient=no
Type=simple
StateDirectory=app
FragmentPath=/etc/systemd/system/app.service
EnvironmentFile=/etc/app/env-with-APP_DB_PASSWORD-hunter2
Environment=APP_DB_PASSWORD=hunter2
ExecStart={ path=/usr/bin/app ; argv[]=/usr/bin/app --db-password hunter2 --token t0ps3cret }

Id=redis.service
LoadState=loaded
Transient=no
Type=notify
StateDirectory=redis
FragmentPath=/usr/lib/systemd/system/redis.service
`,
		containers: map[string]string{"docker": "fff666\t/srv/redis\n"},
	}
	procs := []Process{{
		PID:  77,
		Name: "redis-server",
		Args: []string{"redis-server", "--requirepass", "hunter2", "--dir", "/var/lib/redis", "--masterauth=t0ps3cret"},
		Unit: "redis.service",
	}}
	running := []Container{{ID: "fff666", Name: "redis-cache", Image: "redis:7", State: "running", Runtime: "docker"}}
	services, _ := discoverServices(runner.run, procs, running)

	encoded, err := json.Marshal(services)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"hunter2", "t0ps3cret", "APP_DB_PASSWORD", "EnvironmentFile", "ExecStart", "requirepass", "masterauth", "db-password"} {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("the report carries %q: %s", secret, encoded)
		}
	}
	// And it is a real report, not an empty one that passes by saying nothing.
	for _, wanted := range []string{"/var/lib/app", "/var/lib/redis", "/srv/redis"} {
		if !strings.Contains(string(encoded), wanted) {
			t.Errorf("the report is missing %q, so it proves nothing: %s", wanted, encoded)
		}
	}
}

// TestTheCapsAreTheOnesTheContractPublishes keeps the numbers in the contract
// from becoming a comment that rots. The server reads a truncated report
// against these caps, and an operator sizing a fleet reads them from the
// contract, so a cap changed here has to be changed there in the same commit.
func TestTheCapsAreTheOnesTheContractPublishes(t *testing.T) {
	contract := loadServiceContract(t)
	for _, c := range []struct {
		name      string
		code, doc int
	}{
		{"describedUnits", serviceLimit, contract.Limits.DescribedUnits},
		{"dataPaths", serviceDataPathLimit, contract.Limits.DataPaths},
		{"configPaths", serviceConfigPathLimit, contract.Limits.ConfigPaths},
		{"relations", serviceRelationLimit, contract.Limits.Relations},
		{"pathChars", servicePathLimit, contract.Limits.PathChars},
		{"nameChars", serviceNameLimit, contract.Limits.NameChars},
	} {
		if c.code != c.doc {
			t.Errorf("%s: the agent caps at %d, the contract publishes %d", c.name, c.code, c.doc)
		}
	}
}

// TestTheDescribeFilterIsTheOneTheContractPublishes does the same for the rule
// deciding which units carry discovery detail, which is the whole reason a
// server may read a null dataPaths as "not a service this model is about".
func TestTheDescribeFilterIsTheOneTheContractPublishes(t *testing.T) {
	contract := loadServiceContract(t)
	kept := propertySet{"LoadState": {contract.Filter.LoadState}, "Type": {"simple"}}
	if !keepUnit(kept) {
		t.Fatalf("a unit matching the contract's filter is not described: %v", kept)
	}
	if contract.Filter.Transient {
		t.Error("the contract says a transient unit is described; the agent never describes one")
	}
	if keepUnit(propertySet{"LoadState": {contract.Filter.LoadState}, "Transient": {"yes"}, "Type": {"simple"}}) {
		t.Error("a transient unit is described")
	}
	for _, excluded := range contract.Filter.ExcludeTypes {
		record := propertySet{"LoadState": {contract.Filter.LoadState}, "Type": {excluded}}
		if keepUnit(record) {
			t.Errorf("the contract excludes Type=%s, the agent describes it", excluded)
		}
	}
	if keepUnit(propertySet{"LoadState": {"not-found"}, "Type": {"simple"}}) {
		t.Error("a unit the node does not have is described")
	}
}

// A packaged database is configured from its own file, so its data directory
// is nowhere in argv: Debian's mysqld, mariadbd and redis-server are all
// started with no path on the command line. The service still runs a database
// and still holds data, so the report names the database it runs whether or
// not a directory was found, and the server reads a database with no data
// directory as "holds data, nobody said where" rather than as a service that
// writes nothing.
func TestADatabaseStartedWithoutADataDirectoryStillSaysItIsADatabase(t *testing.T) {
	procs := []Process{
		// Exactly how the packages start them: a config file and nothing else.
		{PID: 10, Name: "mysqld", Args: []string{"/usr/sbin/mysqld"}, Unit: "mysql.service"},
		{PID: 20, Name: "mariadbd", Args: []string{"/usr/sbin/mariadbd"}, Unit: "mariadb.service"},
		{PID: 30, Name: "redis-server", Args: []string{"redis-server", "192.0.2.10:6379"}, ContainerID: "cafe1234beef"},
		// Started with the directory named, which keeps working as it did.
		{PID: 40, Name: "mongod", Args: []string{"mongod", "--dbpath", "/srv/mongo"}, Unit: "mongod.service"},
		{PID: 50, Name: "postgres", Args: []string{"postgres", "--pgdata=/srv/pg"}, Unit: "postgresql.service"},
		// Not a database: nothing is claimed about it either way.
		{PID: 60, Name: "nginx", Args: []string{"nginx", "-g", "daemon off;"}, Unit: "nginx.service"},
	}
	units := []string{"mysql.service", "mariadb.service", "mongod.service", "postgresql.service", "nginx.service"}
	listed, show := "", ""
	for _, unit := range units {
		listed += unitLine(unit, "loaded", "active", "running")
		show += "Id=" + unit + "\nLoadState=loaded\nTransient=no\nType=notify\n\n"
	}
	runner := &fakeRunner{
		listUnits:  listed,
		show:       show,
		containers: map[string]string{"docker": "cafe1234beef\t\n"},
	}
	running := []Container{{ID: "cafe1234beef", Name: "redis", Image: "redis:7", State: "running", Runtime: "docker"}}
	services, _ := discoverServices(runner.run, procs, running)
	got := byName(services)

	for _, want := range []struct{ service, database string }{
		{"mysql.service", "mysqld"},
		{"mariadb.service", "mariadbd"},
		{"redis", "redis-server"},
	} {
		row := got[want.service]
		if row.Database != want.database {
			t.Errorf("%s database = %q, want %q", want.service, row.Database, want.database)
		}
		// The directory is genuinely unknown: nothing is invented for it.
		if len(row.DataPaths) != 0 {
			t.Errorf("%s data paths = %+v, want none; a default path is a guess", want.service, row.DataPaths)
		}
		if row.DataPaths == nil {
			t.Errorf("%s was looked at, so its path list is [] and not null", want.service)
		}
	}
	// A directory the arguments do name still lands on the service, by every
	// flag spelling the packages use.
	for _, want := range []struct{ service, database, directory string }{
		{"mongod.service", "mongod", "/srv/mongo"},
		{"postgresql.service", "postgres", "/srv/pg"},
	} {
		row := got[want.service]
		path := []ServicePath{{Path: want.directory, Signal: SignalDatabaseDataDirectory}}
		if row.Database != want.database || !reflect.DeepEqual(row.DataPaths, path) {
			t.Errorf("%s = %q with %+v, want %q at %s", want.service, row.Database, row.DataPaths, want.database, want.directory)
		}
	}
	if row := got["nginx.service"]; row.Database != "" {
		t.Errorf("nginx.service database = %q, want none", row.Database)
	}
}

// Every database the contract names is one this agent recognises, and every
// one it recognises is in the contract: a program missing from the allowlist
// is a database the whole feature reads as holding no data.
func TestEveryDatabaseProgramTheContractNamesIsRecognised(t *testing.T) {
	contract := loadServiceContract(t)
	if len(contract.DatabasePrograms) == 0 {
		t.Fatal("the contract names no database programs")
	}
	mine := slices.Sorted(maps.Keys(databaseProcesses))
	if document := slices.Sorted(slices.Values(contract.DatabasePrograms)); !reflect.DeepEqual(mine, document) {
		t.Errorf("serviceDatabasePrograms: the agent has %v, the contract has %v", mine, document)
	}
	flags := slices.Sorted(maps.Keys(databaseDataFlags))
	if document := slices.Sorted(slices.Values(contract.DatabaseDataFlags)); !reflect.DeepEqual(flags, document) {
		t.Errorf("serviceDatabaseDataFlags: the agent has %v, the contract has %v", flags, document)
	}
	// And each one is recognised through the whole discovery path, not just in
	// the map: the packages run these under systemd with no directory named.
	for _, program := range contract.DatabasePrograms {
		unit := program + ".service"
		runner := &fakeRunner{
			listUnits: unitLine(unit, "loaded", "active", "running"),
			show:      "Id=" + unit + "\nLoadState=loaded\nTransient=no\nType=notify\n",
		}
		procs := []Process{{PID: 1, Name: program, Args: []string{program}, Unit: unit}}
		services, _ := discoverServices(runner.run, procs, nil)
		if row := byName(services)[unit]; row.Database != program {
			t.Errorf("%s database = %q, want %q", unit, row.Database, program)
		}
	}
}

// A unit outside the agent's DR filter keeps its null lists, database or not:
// one process does not make a boot-time task a service worth recovering, and
// claiming it does would say the rest of its paths were looked for.
func TestADatabaseUnderAnUndescribedUnitDoesNotDescribeIt(t *testing.T) {
	runner := &fakeRunner{
		listUnits: unitLine("mysql-init.service", "loaded", "active", "exited"),
		show:      "Id=mysql-init.service\nLoadState=loaded\nTransient=no\nType=oneshot\n",
	}
	procs := []Process{{PID: 9, Name: "mysqld", Args: []string{"mysqld"}, Unit: "mysql-init.service"}}
	services, _ := discoverServices(runner.run, procs, nil)
	row := byName(services)["mysql-init.service"]
	if row.Database != "" || row.DataPaths != nil {
		t.Errorf("an undescribed unit was described: %+v", row)
	}
}
