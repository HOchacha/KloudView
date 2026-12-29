package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A service check is the first thing in this product that says a service
// answered rather than that a socket is open on the node. These tests are
// about what a person may write down, who may write it, and what the record
// says afterwards. The readings themselves are in the files beside this one.

// checkFixture is the protection fixture with the two things a check needs
// that no setting can supply in production: a guard that may reach the fakes a
// test starts, and a credential directory.
type checkFixture struct {
	*protectionFixture
	group protectionGroupBody
}

func newCheckFixture(t *testing.T, credentials map[string]string) *checkFixture {
	t.Helper()
	base := newProtectionFixture(t)
	base.server.outbound = loopbackGuard()
	base.server.credentials = credentialDir(t, credentials)
	f := &checkFixture{protectionFixture: base}
	f.group = base.create(fmt.Sprintf(`{"name":"Core banking","primarySiteId":%q,"profileId":"finance","tier":"core","rtoMinutes":180,"rpoMinutes":0,"coreBusinessFunction":true,"owner":{"kind":"user","id":"kim"},"members":[{"nodeId":%q,"service":"mysql","startOrder":1},{"nodeId":%q,"service":"redis","startOrder":2}]}`,
		base.seoul, base.nodeA, base.nodeB))
	return f
}

// declare posts a check and fails the test if it was refused.
func (f *checkFixture) declare(body string) domain.ServiceCheck {
	f.t.Helper()
	got := f.call(http.MethodPost, "/api/v1/service-checks", body)
	if got.Code != http.StatusCreated {
		f.t.Fatalf("declare check = %d %s", got.Code, got.Body.String())
	}
	return decodeCheck(f.t, got)
}

func decodeCheck(t *testing.T, got *httptest.ResponseRecorder) domain.ServiceCheck {
	t.Helper()
	var check domain.ServiceCheck
	if err := json.Unmarshal(got.Body.Bytes(), &check); err != nil {
		t.Fatalf("%v in %s", err, got.Body.String())
	}
	return check
}

func decodeResult(t *testing.T, got *httptest.ResponseRecorder) domain.ServiceCheckResult {
	t.Helper()
	var result domain.ServiceCheckResult
	if err := json.Unmarshal(got.Body.Bytes(), &result); err != nil {
		t.Fatalf("%v in %s", err, got.Body.String())
	}
	return result
}

// httpCheckOn is a declaration for an HTTP check against a fake this test
// started, by the fake's own base URL.
func (f *checkFixture) httpCheckOn(base, extra string) string {
	f.t.Helper()
	host, port := splitFakeAddress(f.t, base)
	return fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"front door","kind":"http","address":%q,"port":%d,"timeoutSeconds":3,"http":{%s}}`,
		f.nodeA, host, port, extra)
}

func splitFakeAddress(t *testing.T, base string) (string, int) {
	t.Helper()
	trimmed := strings.TrimPrefix(strings.TrimPrefix(base, "http://"), "https://")
	host, port, found := strings.Cut(trimmed, ":")
	if !found {
		t.Fatalf("%s is not an address and a port", base)
	}
	var number int
	if _, err := fmt.Sscanf(port, "%d", &number); err != nil {
		t.Fatalf("%s has no port: %v", base, err)
	}
	return host, number
}

// run asks the server to take one reading now.
func (f *checkFixture) run(id string) domain.ServiceCheckResult {
	f.t.Helper()
	got := f.call(http.MethodPost, "/api/v1/service-checks/"+id+"/run", "")
	if got.Code != http.StatusOK {
		f.t.Fatalf("run check = %d %s", got.Code, got.Body.String())
	}
	return decodeResult(f.t, got)
}

// ---- what a person may write down ----

// The shape of the record, read back as it was written.
func TestAServiceCheckIsWrittenDownAgainstOneServiceOfOneNode(t *testing.T) {
	f := newCheckFixture(t, nil)
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"front door","kind":"http","address":"192.0.2.10","port":8080,"http":{"method":"GET","path":"/healthz","acceptStatus":[200],"bodyContains":"ok"}}`, f.nodeA))
	if check.ID == "" || check.NodeID != f.nodeA || check.Service != "mysql" {
		t.Fatalf("check = %+v", check)
	}
	if check.Kind != domain.ServiceCheckHTTP || check.Address != "192.0.2.10" || check.Port != 8080 {
		t.Fatalf("check = %+v", check)
	}
	// A timeout nobody gave is the default, not nothing: a check with no
	// bound is a check that can hang a procedure.
	if check.TimeoutSeconds != domain.ServiceCheckTimeoutDefault {
		t.Fatalf("timeout = %d, want the default %d", check.TimeoutSeconds, domain.ServiceCheckTimeoutDefault)
	}
	if check.HTTP == nil || check.HTTP.BodyContains != "ok" {
		t.Fatalf("http = %+v", check.HTTP)
	}
	listed := f.call(http.MethodGet, "/api/v1/service-checks?nodeId="+f.nodeA+"&service=mysql", "")
	var body struct{ Items []domain.ServiceCheck }
	if err := json.Unmarshal(listed.Body.Bytes(), &body); err != nil || len(body.Items) != 1 {
		t.Fatalf("list = %d %s", listed.Code, listed.Body.String())
	}
}

// Every address goes through the rules that decide what this server may dial,
// at the moment it is written down, so the refusal reaches the person typing
// it rather than a procedure at three in the morning.
func TestACheckAddressGoesThroughTheAddressRules(t *testing.T) {
	f := newCheckFixture(t, nil)
	// The guard a server is actually built with. The fixture's own guard may
	// reach the fakes these tests start, which is the one thing no setting in
	// production can do.
	f.server.outbound = newOutboundGuard()
	for index, row := range []struct{ address, rule string }{
		{"127.0.0.1", "loopback"},
		{"169.254.169.254", "link-local"},
		{"100.100.100.200", "carrier-grade NAT"},
		{"::ffff:127.0.0.1", "loopback"},
		{"192.0.0.1", "IETF protocol assignments"},
	} {
		got := f.call(http.MethodPost, "/api/v1/service-checks", fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"check %d","kind":"tcp","address":%q,"port":5432}`, f.nodeA, index, row.address))
		if got.Code != http.StatusBadRequest {
			t.Errorf("%s was accepted: %d %s", row.address, got.Code, got.Body.String())
			continue
		}
		if !strings.Contains(got.Body.String(), row.rule) {
			t.Errorf("%s was refused with %s, which does not name the %s rule", row.address, got.Body.String(), row.rule)
		}
	}
}

// A name that resolves to a refused address is refused, and the refusal names
// the name and what it came back as.
func TestANameResolvingToARefusedAddressIsRefusedWhenWrittenDown(t *testing.T) {
	f := newCheckFixture(t, nil)
	f.server.outbound = outboundGuard{resolve: fixedResolver(map[string][]string{
		"service.example.invalid": {"169.254.169.254"},
	})}
	got := f.call(http.MethodPost, "/api/v1/service-checks", fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"n","kind":"tcp","address":"service.example.invalid","port":5432}`, f.nodeA))
	if got.Code != http.StatusBadRequest {
		t.Fatalf("accepted: %d %s", got.Code, got.Body.String())
	}
	if !strings.Contains(got.Body.String(), "service.example.invalid") || !strings.Contains(got.Body.String(), "169.254.169.254") {
		t.Fatalf("refusal = %s", got.Body.String())
	}
}

// A name nothing answers for yet is kept. On a disaster day the name is one of
// the things that moves, so refusing a declaration because the name does not
// resolve today would refuse exactly the check a failover needs.
func TestANameThatDoesNotResolveYetIsStillWrittenDown(t *testing.T) {
	f := newCheckFixture(t, nil)
	f.server.outbound = outboundGuard{resolve: fixedResolver(nil)}
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"n","kind":"tcp","address":"not-yet.example.invalid","port":5432}`, f.nodeA))
	if check.Address != "not-yet.example.invalid" {
		t.Fatalf("check = %+v", check)
	}
}

// What each kind may and may not carry. A declaration that names an HTTP body
// on a TCP check, or a method nobody reads, is a mistake found when it is
// saved rather than on the day.
func TestAServiceCheckRefusesADeclarationThatCannotBeCarriedOut(t *testing.T) {
	f := newCheckFixture(t, map[string]string{
		"db-login": "username = kloudview\n",
		"db-cert":  clientCertificatePEM(t),
	})
	for _, row := range []struct{ name, body, says string }{
		{"an unknown kind", `"kind":"ssh","address":"192.0.2.10","port":22`, "kind"},
		{"a port nobody can dial", `"kind":"tcp","address":"192.0.2.10","port":0`, "port"},
		{"a port past the range", `"kind":"tcp","address":"192.0.2.10","port":70000`, "port"},
		{"a TCP check with an HTTP block", `"kind":"tcp","address":"192.0.2.10","port":80,"http":{"method":"GET","path":"/"}`, "tcp"},
		{"an HTTP check with no block", `"kind":"http","address":"192.0.2.10","port":80`, "http"},
		{"a method that writes", `"kind":"http","address":"192.0.2.10","port":80,"http":{"method":"POST","path":"/"}`, "GET"},
		{"a path that is not one", `"kind":"http","address":"192.0.2.10","port":80,"http":{"method":"GET","path":"healthz"}`, "/"},
		{"a status nobody answers", `"kind":"http","address":"192.0.2.10","port":80,"http":{"method":"GET","path":"/","acceptStatus":[999]}`, "status"},
		{"text expected of a HEAD", `"kind":"http","address":"192.0.2.10","port":80,"http":{"method":"HEAD","path":"/","bodyContains":"ok"}`, "HEAD"},
		{"a pin that is not a digest", `"kind":"http","address":"192.0.2.10","port":443,"http":{"method":"GET","path":"/","trust":{"mode":"pin","pin":"nothex"}}`, "sha256:"},
		{"a CA that is not there", `"kind":"http","address":"192.0.2.10","port":443,"http":{"method":"GET","path":"/","trust":{"mode":"ca","caRef":"missing"}}`, "missing"},
		{"a database check with no credential", `"kind":"postgresql","address":"192.0.2.10","port":5432,"database":{"database":"core"}`, "credential"},
		{"a credential that is not there", `"kind":"postgresql","address":"192.0.2.10","port":5432,"database":{"database":"core","credentialRef":"absent"}`, "absent"},
		{"a PostgreSQL check with no database", `"kind":"postgresql","address":"192.0.2.10","port":5432,"database":{"credentialRef":"db-login"}`, "database"},
		{"a timeout past the bound", `"kind":"tcp","address":"192.0.2.10","port":80,"timeoutSeconds":600`, "timeout"},
		{"a client certificate with no TLS to present it on", `"kind":"postgresql","address":"192.0.2.10","port":5432,"database":{"database":"core","credentialRef":"db-login","clientCertificateRef":"db-cert"}`, "never be presented"},
	} {
		body := fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"n",%s}`, f.nodeA, row.body)
		got := f.call(http.MethodPost, "/api/v1/service-checks", body)
		if got.Code != http.StatusBadRequest {
			t.Errorf("%s was accepted: %d %s", row.name, got.Code, got.Body.String())
			continue
		}
		if !strings.Contains(strings.ToLower(got.Body.String()), strings.ToLower(row.says)) {
			t.Errorf("%s was refused with %s, which does not say %q", row.name, got.Body.String(), row.says)
		}
	}
}

// A password that would cross a connection nothing encrypted is refused when
// it is written down. The refusal says the credential names a password and
// the check has no TLS, and nothing about the password itself.
func TestAStoredPasswordIsRefusedOverAConnectionWithNoTLS(t *testing.T) {
	f := newCheckFixture(t, map[string]string{"db-login": "username = kloudview\npassword = Sgk8s!ecret\n"})
	got := f.call(http.MethodPost, "/api/v1/service-checks", fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"n","kind":"postgresql","address":"192.0.2.10","port":5432,"database":{"database":"core","credentialRef":"db-login"}}`, f.nodeA))
	if got.Code != http.StatusBadRequest {
		t.Fatalf("accepted: %d %s", got.Code, got.Body.String())
	}
	if strings.Contains(got.Body.String(), "Sgk8s!ecret") {
		t.Fatalf("the refusal carried the password: %s", got.Body.String())
	}
	if !strings.Contains(got.Body.String(), "password") {
		t.Fatalf("refusal = %s", got.Body.String())
	}
}

// The shape to prefer: a user name and nothing else, with the database
// deciding by its own host-based rules whether this server may connect. It
// needs no TLS and stores no secret at all.
func TestACheckWithNoSecretAtAllIsAccepted(t *testing.T) {
	f := newCheckFixture(t, map[string]string{"db-login": "username = kloudview\n"})
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"accepts writes","kind":"postgresql","address":"192.0.2.10","port":5432,"database":{"database":"core","credentialRef":"db-login"}}`, f.nodeA))
	if check.Database == nil || check.Database.CredentialRef != "db-login" {
		t.Fatalf("database = %+v", check.Database)
	}
}

// One service carries a handful of checks and no more, so a procedure cannot
// ask the same question twenty ways.
func TestOneServiceCarriesABoundedNumberOfChecks(t *testing.T) {
	f := newCheckFixture(t, nil)
	for i := range domain.ServiceChecksPerService {
		f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"check %d","kind":"tcp","address":"192.0.2.10","port":%d}`, f.nodeA, i, 5000+i))
	}
	got := f.call(http.MethodPost, "/api/v1/service-checks", fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"one too many","kind":"tcp","address":"192.0.2.10","port":5999}`, f.nodeA))
	if got.Code != http.StatusBadRequest {
		t.Fatalf("the %dth check was accepted: %d %s", domain.ServiceChecksPerService+1, got.Code, got.Body.String())
	}
}

// A check names a service of a node this product knows and the caller may
// reach. A node outside their scope is refused even where naming it would
// change nothing.
func TestWritingACheckNeedsTheNodeAndTheGrantForIt(t *testing.T) {
	f := newCheckFixture(t, nil)
	bindViewer(f.server)
	got := f.as("test-viewer", http.MethodPost, "/api/v1/service-checks", fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"n","kind":"tcp","address":"192.0.2.10","port":80}`, f.nodeA))
	if got.Code != http.StatusForbidden {
		t.Fatalf("a reader wrote a check: %d %s", got.Code, got.Body.String())
	}
	missing := f.call(http.MethodPost, "/api/v1/service-checks", `{"nodeId":"node-nowhere","service":"mysql","name":"n","kind":"tcp","address":"192.0.2.10","port":80}`)
	if missing.Code != http.StatusBadRequest {
		t.Fatalf("a check against no node: %d %s", missing.Code, missing.Body.String())
	}
}

// Writing one down is audited field by field, the way a change to what a group
// commits to is: a check is what a bank will be told the recovery was proved
// by.
func TestEveryChangeToACheckIsAudited(t *testing.T) {
	f := newCheckFixture(t, nil)
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"front door","kind":"tcp","address":"192.0.2.10","port":8080}`, f.nodeA))
	found := auditedCheckChanges(f, check.ID)
	if len(found) != 1 || found[0] != "created" {
		t.Fatalf("after one declaration the audit log says %v", found)
	}
	updated := f.call(http.MethodPut, "/api/v1/service-checks/"+check.ID, fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"front door","kind":"tcp","address":"192.0.2.11","port":8080,"updatedAt":%q}`, f.nodeA, check.UpdatedAt.Format("2006-01-02T15:04:05.999999999Z07:00")))
	if updated.Code != http.StatusOK {
		t.Fatalf("update = %d %s", updated.Code, updated.Body.String())
	}
	if deleted := f.call(http.MethodDelete, "/api/v1/service-checks/"+check.ID, ""); deleted.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", deleted.Code, deleted.Body.String())
	}
	// The log is read newest first, which is the order a person reviewing a
	// day reads it in.
	found = auditedCheckChanges(f, check.ID)
	if strings.Join(found, ",") != "deleted,updated,created" {
		t.Fatalf("the audit log says %v", found)
	}
}

func auditedCheckChanges(f *checkFixture, id string) []string {
	f.t.Helper()
	changes := []string{}
	for _, event := range f.memory.Audit() {
		if event.Action == domain.AuditServiceCheck && event.Metadata["checkId"] == id {
			changes = append(changes, event.Metadata["change"])
		}
	}
	return changes
}

// An edit against a record somebody else already changed is refused rather
// than written over.
func TestACheckEditedFromAStaleReadIsRefused(t *testing.T) {
	f := newCheckFixture(t, nil)
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"n","kind":"tcp","address":"192.0.2.10","port":8080}`, f.nodeA))
	stale := check.UpdatedAt.Add(-time.Second).Format("2006-01-02T15:04:05.999999999Z07:00")
	got := f.call(http.MethodPut, "/api/v1/service-checks/"+check.ID, fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"n","kind":"tcp","address":"192.0.2.12","port":8080,"updatedAt":%q}`, f.nodeA, stale))
	if got.Code != http.StatusConflict {
		t.Fatalf("a stale edit = %d %s", got.Code, got.Body.String())
	}
}

// A node that is deleted takes its checks with it. Left behind, they would be
// an instruction to dial an address on behalf of a node nothing can open.
func TestDeletingANodeForgetsItsChecks(t *testing.T) {
	f := newCheckFixture(t, nil)
	// A third node, in no protection group, because a node a group holds
	// cannot be deleted until the group lets it go.
	agent := f.enrol("node-03")
	f.report(agent, "node-03", redisRow)
	check := f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"redis","name":"n","kind":"tcp","address":"192.0.2.10","port":6379}`, agent.Agent.NodeID))
	if got := f.call(http.MethodDelete, "/api/v1/agents/"+agent.Agent.ID, ""); got.Code != http.StatusNoContent {
		t.Fatalf("delete agent = %d %s", got.Code, got.Body.String())
	}
	if _, ok := f.memory.ServiceCheck(check.ID); ok {
		t.Fatal("the check of a deleted node is still stored")
	}
}

// A group's checks are its members' checks. This is the question the console
// and the engine ask, so it is answered in one request rather than one per
// member.
func TestAGroupsChecksAreItsMembersChecks(t *testing.T) {
	f := newCheckFixture(t, nil)
	f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"a","kind":"tcp","address":"192.0.2.10","port":3306}`, f.nodeA))
	f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"redis","name":"b","kind":"tcp","address":"192.0.2.11","port":6379}`, f.nodeB))
	// A service in no group, which must not appear.
	f.declare(fmt.Sprintf(`{"nodeId":%q,"service":"ssh.service","name":"c","kind":"tcp","address":"192.0.2.12","port":22}`, f.nodeA))
	got := f.call(http.MethodGet, "/api/v1/service-checks?groupId="+f.group.ID, "")
	var body struct{ Items []domain.ServiceCheck }
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatalf("%v in %s", err, got.Body.String())
	}
	names := []string{}
	for _, check := range body.Items {
		names = append(names, check.Name)
	}
	if strings.Join(names, ",") != "a,b" {
		t.Fatalf("the group's checks are %v", names)
	}
}

// One refused address among several refuses the whole name. A service whose
// name answers with one address this server may dial and one it may not is not
// a name anybody should be dialling, and picking the allowed one would make
// the check's behaviour depend on which answer came back first.
func TestANameWithOneRefusedAddressIsRefusedWhole(t *testing.T) {
	f := newCheckFixture(t, nil)
	f.server.outbound = outboundGuard{resolve: fixedResolver(map[string][]string{
		"split.example.invalid": {"192.0.2.10", "127.0.0.1"},
	})}
	got := f.call(http.MethodPost, "/api/v1/service-checks", fmt.Sprintf(`{"nodeId":%q,"service":"mysql","name":"n","kind":"tcp","address":"split.example.invalid","port":5432}`, f.nodeA))
	if got.Code != http.StatusBadRequest {
		t.Fatalf("accepted: %d %s", got.Code, got.Body.String())
	}
	if !strings.Contains(got.Body.String(), "loopback") {
		t.Fatalf("refusal = %s", got.Body.String())
	}
}
