package actuator

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// rootOwned makes a loader that reads modes from the real file and answers
// "root" for every owner. A test cannot create a file root owns, and the owner
// is the one part of the check user space cannot set up.
func rootOwned() Loader {
	return Loader{Owner: func(fs.FileInfo) (uint32, bool) { return 0, true }}
}

func writeDeclaration(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	// t.TempDir() takes the process umask, which on a build host leaves the
	// directory group-writable. The real /etc/kloudview is 0755 root, so the
	// test holds its stand-in to the same thing.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	path := filepath.Join(dir, "actions.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

// Nothing is allowed by default: a host with no file declares nothing, and
// every action against it is refused rather than attempted.
func TestMissingDeclarationAllowsNothing(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	declared := rootOwned().Load(filepath.Join(dir, "actions.json"))
	if declared.State != DeclarationMissing {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationMissing)
	}
	if _, err := declared.Service("nginx.service", VerbRestart); err == nil {
		t.Fatal("a missing declaration allowed a restart")
	}
	if _, err := declared.Cluster("pg-main"); err == nil {
		t.Fatal("a missing declaration allowed a promote")
	}
	if _, err := declared.VIP("pg-vip"); err == nil {
		t.Fatal("a missing declaration allowed a vip")
	}
}

// An empty document is a declaration that says nothing, which is not the same
// as a file nobody wrote, and allows just as little.
func TestEmptyDeclarationAllowsNothing(t *testing.T) {
	declared := rootOwned().Load(writeDeclaration(t, `{"version":1}`))
	if declared.State != DeclarationRead {
		t.Fatalf("state = %q (%s)", declared.State, declared.Reason)
	}
	if _, err := declared.Service("nginx.service", VerbRestart); err == nil {
		t.Fatal("an empty declaration allowed a restart")
	}
}

// Each verb is declared on its own. A unit that may be restarted may not be
// fenced unless the file says so: fencing holds a service down, which is not
// what somebody who wrote "restart" asked for.
func TestEachVerbIsDeclaredOnItsOwn(t *testing.T) {
	path := writeDeclaration(t, `{"version":1,"services":[
	  {"unit":"nginx.service","restart":true}
	]}`)
	declared := rootOwned().Load(path)
	if declared.State != DeclarationRead {
		t.Fatalf("state = %q (%s)", declared.State, declared.Reason)
	}
	if _, err := declared.Service("nginx.service", VerbRestart); err != nil {
		t.Fatalf("restart refused: %v", err)
	}
	for _, verb := range []string{VerbStart, VerbFence} {
		if _, err := declared.Service("nginx.service", verb); err == nil {
			t.Errorf("%s was allowed by a declaration that only says restart", verb)
		}
	}
	if _, err := declared.Service("sshd.service", VerbRestart); err == nil {
		t.Error("a unit the declaration does not name was allowed")
	}
}

// A fence has to prove the service's port is closed, so the entry has to say
// which ports those are. An entry that leaves them out is a proof nobody could
// run, and the whole file is refused rather than fencing on a weaker promise.
// An explicit empty list is how an operator says the service listens on none.
func TestFenceNeedsItsPortsStated(t *testing.T) {
	declared := rootOwned().Load(writeDeclaration(t, `{"version":1,"services":[
	  {"unit":"nginx.service","fence":true}
	]}`))
	if declared.State != DeclarationMalformed {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationMalformed)
	}
	ok := rootOwned().Load(writeDeclaration(t, `{"version":1,"services":[
	  {"unit":"batch.service","fence":true,"ports":[]}
	]}`))
	if ok.State != DeclarationRead {
		t.Fatalf("an explicit empty port list was refused: %s", ok.Reason)
	}
	entry, err := ok.Service("batch.service", VerbFence)
	if err != nil {
		t.Fatalf("fence refused: %v", err)
	}
	if len(entry.FencePorts()) != 0 {
		t.Fatalf("ports = %v, want none", entry.FencePorts())
	}
}

// A unit name is held to a shape before it is ever an argument. The whole file
// is refused, because a declaration with one unreadable entry is a declaration
// nobody can say the meaning of.
func TestUnitNamesAreHeldToAShape(t *testing.T) {
	for _, unit := range []string{
		"nginx", "ngi nx.service", "../../etc/passwd", "-x.service", "a/b.service",
		"nginx.service\n", "nginx.socket;rm", "@.service",
	} {
		declared := rootOwned().Load(writeDeclaration(t, `{"version":1,"services":[{"unit":`+jsonString(unit)+`,"restart":true}]}`))
		if declared.State != DeclarationMalformed {
			t.Errorf("unit %q was accepted (state %q)", unit, declared.State)
		}
	}
	// A template instance is a real unit and is accepted; the bare template is
	// not, because systemd cannot act on one.
	instance := rootOwned().Load(writeDeclaration(t, `{"version":1,"services":[{"unit":"getty@tty3.service","restart":true}]}`))
	if instance.State != DeclarationRead {
		t.Errorf("a template instance was refused: %s", instance.Reason)
	}
	bare := rootOwned().Load(writeDeclaration(t, `{"version":1,"services":[{"unit":"getty@.service","restart":true}]}`))
	if bare.State != DeclarationMalformed {
		t.Errorf("a bare template was accepted (state %q)", bare.State)
	}
}

// A declaration anyone could rewrite is not a limit. The check is the file and
// every directory above it.
func TestADeclarationOthersCanWriteIsRefused(t *testing.T) {
	path := writeDeclaration(t, `{"version":1}`)
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	declared := rootOwned().Load(path)
	if declared.State != DeclarationUnsafe {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationUnsafe)
	}
}

func TestADeclarationNotOwnedByRootIsRefused(t *testing.T) {
	path := writeDeclaration(t, `{"version":1}`)
	declared := Loader{Owner: func(fs.FileInfo) (uint32, bool) { return 1000, true }}.Load(path)
	if declared.State != DeclarationUnsafe {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationUnsafe)
	}
}

// A symbolic link in place of the file is how one account points a privileged
// reader at a document it wrote somewhere else.
func TestASymlinkInPlaceOfTheDeclarationIsRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	real := filepath.Join(dir, "mine.json")
	if err := os.WriteFile(real, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	link := filepath.Join(dir, "actions.json")
	if err := os.Symlink(real, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	declared := rootOwned().Load(link)
	if declared.State != DeclarationUnsafe {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationUnsafe)
	}
}

// A named pipe would hold a privileged reader open for as long as whoever made
// it likes.
func TestAFifoInPlaceOfTheDeclarationIsRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	path := filepath.Join(dir, "actions.json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	declared := rootOwned().Load(path)
	if declared.State != DeclarationUnsafe {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationUnsafe)
	}
}

// Very long input: the reader stops at a bound rather than reading whatever is
// put in front of it.
func TestAnOversizedDeclarationIsRefused(t *testing.T) {
	body := make([]byte, MaxDeclarationBytes+1)
	for i := range body {
		body[i] = ' '
	}
	declared := rootOwned().Load(writeDeclaration(t, string(body)))
	if declared.State != DeclarationTooLarge {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationTooLarge)
	}
}

// A document version this build does not read is refused whole rather than
// half-read.
func TestAnUnknownVersionIsRefused(t *testing.T) {
	for _, body := range []string{`{"version":2}`, `{}`, `{"version":0}`} {
		declared := rootOwned().Load(writeDeclaration(t, body))
		if declared.State != DeclarationMalformed {
			t.Errorf("%s accepted (state %q)", body, declared.State)
		}
	}
}

// A key the format does not have is refused. A file whose unknown keys were
// skipped would let a typo turn a limit off silently.
func TestAnUnknownKeyIsRefused(t *testing.T) {
	declared := rootOwned().Load(writeDeclaration(t, `{"version":1,"serivces":[{"unit":"nginx.service","restart":true}]}`))
	if declared.State != DeclarationMalformed {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationMalformed)
	}
}

// Two entries for one unit leave the question of which one decides.
func TestDuplicateEntriesAreRefused(t *testing.T) {
	declared := rootOwned().Load(writeDeclaration(t, `{"version":1,"services":[
	  {"unit":"nginx.service","restart":true},
	  {"unit":"nginx.service","fence":true,"ports":[80]}
	]}`))
	if declared.State != DeclarationMalformed {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationMalformed)
	}
}

// A promote names a cluster the file declares, and the file is the only place
// the system identifier it must match is written down.
func TestClusterEntry(t *testing.T) {
	declared := rootOwned().Load(writeDeclaration(t, `{"version":1,"postgres":[
	  {"cluster":"pg-main","systemIdentifier":"7312345678901234567","socketDir":"/var/run/postgresql","database":"postgres","user":"kloudview_promote"}
	]}`))
	if declared.State != DeclarationRead {
		t.Fatalf("state = %q (%s)", declared.State, declared.Reason)
	}
	cluster, err := declared.Cluster("pg-main")
	if err != nil {
		t.Fatalf("cluster refused: %v", err)
	}
	if cluster.SystemIdentifier != "7312345678901234567" || cluster.Port != DefaultPostgresPort {
		t.Fatalf("cluster = %+v", cluster)
	}
	if _, err := declared.Cluster("pg-other"); err == nil {
		t.Error("an undeclared cluster was allowed")
	}
}

// A cluster with no system identifier could be promoted on any host that
// answered, which is the one mistake a promote must not make.
func TestAClusterNeedsASystemIdentifier(t *testing.T) {
	declared := rootOwned().Load(writeDeclaration(t, `{"version":1,"postgres":[
	  {"cluster":"pg-main","socketDir":"/var/run/postgresql"}
	]}`))
	if declared.State != DeclarationMalformed {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationMalformed)
	}
}

// The address and the interface come from the file, never from the request: a
// request names a declared vip and nothing else.
func TestVIPEntry(t *testing.T) {
	declared := rootOwned().Load(writeDeclaration(t, `{"version":1,"vips":[
	  {"name":"pg-vip","address":"192.0.2.50/24","interface":"eth0"}
	]}`))
	if declared.State != DeclarationRead {
		t.Fatalf("state = %q (%s)", declared.State, declared.Reason)
	}
	vip, err := declared.VIP("pg-vip")
	if err != nil {
		t.Fatalf("vip refused: %v", err)
	}
	if vip.Address != "192.0.2.50/24" || vip.Interface != "eth0" {
		t.Fatalf("vip = %+v", vip)
	}
}

func TestVIPAddressesAreHeldToAShape(t *testing.T) {
	for _, entry := range []string{
		`{"name":"v","address":"192.0.2.50","interface":"eth0"}`,
		`{"name":"v","address":"not-an-address/24","interface":"eth0"}`,
		`{"name":"v","address":"192.0.2.50/33","interface":"eth0"}`,
		`{"name":"v","address":"192.0.2.50/24","interface":"eth 0"}`,
		`{"name":"v","address":"192.0.2.50/24","interface":"-eth0"}`,
		`{"name":"v","address":"192.0.2.50/24"}`,
		`{"name":"v","address":"2001:db8::1/64","interface":"eth0"}`,
	} {
		declared := rootOwned().Load(writeDeclaration(t, `{"version":1,"vips":[`+entry+`]}`))
		if declared.State != DeclarationMalformed {
			t.Errorf("%s accepted (state %q)", entry, declared.State)
		}
	}
}

// The digest is what a report says about which declaration was in force,
// without saying anything that is in it.
func TestDigestChangesWithTheFile(t *testing.T) {
	one := rootOwned().Load(writeDeclaration(t, `{"version":1}`))
	two := rootOwned().Load(writeDeclaration(t, `{"version":1,"services":[{"unit":"nginx.service","restart":true}]}`))
	if one.Digest == "" || one.Digest == two.Digest {
		t.Fatalf("digests %q and %q", one.Digest, two.Digest)
	}
}

// What the agent is allowed to learn: the names and verbs, never a password
// file path, a socket directory or a system identifier.
func TestSummarySaysNamesAndVerbsOnly(t *testing.T) {
	declared := rootOwned().Load(writeDeclaration(t, `{"version":1,
	 "services":[{"unit":"nginx.service","restart":true,"start":true,"fence":true,"ports":[80]}],
	 "postgres":[{"cluster":"pg-main","systemIdentifier":"7312345678901234567","socketDir":"/var/run/postgresql","user":"kloudview_promote","passwordFile":"/etc/kloudview/pgpass"}],
	 "vips":[{"name":"pg-vip","address":"192.0.2.50/24","interface":"eth0"}]}`))
	if declared.State != DeclarationRead {
		t.Fatalf("state = %q (%s)", declared.State, declared.Reason)
	}
	summary := declared.Summary()
	if len(summary.Services) != 1 || summary.Services[0].Unit != "nginx.service" || len(summary.Services[0].Verbs) != 3 {
		t.Fatalf("services = %+v", summary.Services)
	}
	if len(summary.Clusters) != 1 || summary.Clusters[0] != "pg-main" {
		t.Fatalf("clusters = %v", summary.Clusters)
	}
	if len(summary.Addresses) != 1 || summary.Addresses[0] != "pg-vip" {
		t.Fatalf("addresses = %v", summary.Addresses)
	}
	for _, secret := range []string{"pgpass", "/var/run/postgresql", "7312345678901234567", "192.0.2.50"} {
		if containsAny(summary, secret) {
			t.Errorf("the summary carries %q", secret)
		}
	}
}

func jsonString(value string) string {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// containsAny reports whether the summary, as it would travel, holds a value
// the agent account is not meant to learn.
func containsAny(summary Summary, value string) bool {
	raw, err := json.Marshal(summary)
	if err != nil {
		panic(err)
	}
	return strings.Contains(string(raw), value)
}
