package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The record of a recovery: what was wrong, who decided what, what each step
// did, and which of its times were measured rather than guessed at. It is read
// after the fact by someone who was not there, so every instant on it has to
// say whose clock it came from, and everything that cannot be known has to be
// named with the reason instead of shown as a zero.

// ---- the record ----

// readRecord is the record as a download gives it.
type readRecord struct {
	Run struct {
		ID        string `json:"id"`
		RunbookID string `json:"runbookId"`
		Status    string `json:"status"`
	} `json:"run"`
	Subject *domain.RunSubject `json:"subject"`
	Times   struct {
		FailureSeen    *time.Time        `json:"failureSeen"`
		DownSince      *time.Time        `json:"downSince"`
		Requested      time.Time         `json:"requested"`
		Approved       *time.Time        `json:"approved"`
		FirstAction    *time.Time        `json:"firstAction"`
		ProvenRecovery *time.Time        `json:"provenRecovery"`
		Measured       []string          `json:"measured"`
		Unknown        map[string]string `json:"unknown"`
	} `json:"times"`
	Steps    []map[string]any `json:"steps"`
	Timeline []map[string]any `json:"timeline"`
}

func TestTheRecordSaysWhichTimesWereMeasuredAndWhichCannotBeKnown(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	run := f.startBuiltin(domain.BuiltinServiceRestart, "kv-drsvc-ok.service")
	f.approve(run.ID)
	f.driveToRestart(run)
	f.upFor("kv-drsvc-ok.service", 5*time.Minute)
	f.server.advanceRun(t.Context(), run.ID)

	code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+run.ID+"/record", "alice", "", ""))
	if code != http.StatusOK {
		t.Fatalf("the record -> %d: %s", code, raw)
	}
	var body struct {
		Items []readRecord `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatalf("%v in %s", err, raw)
	}
	if len(body.Items) != 1 {
		t.Fatalf("the record carries %d entries", len(body.Items))
	}
	record := body.Items[0]
	if record.Subject == nil || record.Subject.Service != "kv-drsvc-ok.service" {
		t.Fatalf("the record does not say what it was about: %+v", record.Subject)
	}
	if record.Times.Approved == nil || record.Times.FirstAction == nil || record.Times.ProvenRecovery == nil {
		t.Fatalf("a run that succeeded has times %+v", record.Times)
	}
	if record.Times.DownSince == nil {
		t.Error("the node reported when it went down and the record does not carry it")
	}
	// A reader must never have to work out which is which.
	if len(record.Times.Measured) == 0 {
		t.Error("nothing names what was measured")
	}
	reason, said := record.Times.Unknown["failureBegan"]
	if !said {
		t.Fatalf("the record does not say when the failure began cannot be known: %v", record.Times.Unknown)
	}
	if !strings.Contains(reason, "five minutes") {
		t.Errorf("the reason does not say why: %q", reason)
	}
	if len(record.Steps) == 0 || len(record.Timeline) == 0 {
		t.Error("the record carries no steps or no timeline")
	}
}

// Nothing was proven on a run that did not succeed.
func TestARunThatDidNotSucceedProvesNothing(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	run := f.startBuiltin(domain.BuiltinServiceRestart, "kv-drsvc-ok.service")
	f.approve(run.ID)
	f.answerNamed(run, "logs.capture", "succeeded", "lines", "")
	f.answerNamed(run, "service.restart", "failed", "", "Job failed")

	code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+run.ID+"/record", "alice", "", ""))
	if code != http.StatusOK {
		t.Fatalf("the record -> %d: %s", code, raw)
	}
	var body struct {
		Items []readRecord `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	if body.Items[0].Times.ProvenRecovery != nil {
		t.Fatalf("a run that did not succeed claims a proven recovery at %s", body.Items[0].Times.ProvenRecovery)
	}
	if _, said := body.Items[0].Times.Unknown["provenRecovery"]; !said {
		t.Errorf("nothing says why nothing was proven: %v", body.Items[0].Times.Unknown)
	}
}

func TestTheRecordDownloadsAsCSVWithTheStepsAndTheHeaderFacts(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	run := f.startBuiltin(domain.BuiltinServiceRestart, "kv-drsvc-ok.service")
	f.approve(run.ID)
	f.driveToRestart(run)

	code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+run.ID+"/record?format=csv", "alice", "", ""))
	if code != http.StatusOK {
		t.Fatalf("the CSV record -> %d: %s", code, raw)
	}
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) < 3 {
		t.Fatalf("the CSV has %d lines: %s", len(lines), raw)
	}
	if !strings.Contains(lines[0], "run") || !strings.Contains(lines[0], "step") {
		t.Errorf("the header is %q", lines[0])
	}
	for _, want := range []string{"kv-drsvc-ok.service", "service.restart", string(domain.DiagnosisStopped)} {
		if !strings.Contains(raw, want) {
			t.Errorf("the CSV does not carry %q", want)
		}
	}
}

// The timeline download is left exactly as it was.
func TestTheTimelineDownloadIsUnchanged(t *testing.T) {
	f := newEngineFixture(t)
	run := f.start(f.procedure("low", stepStatus), "alice")
	code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+run.ID+"/timeline", "alice", "", ""))
	if code != http.StatusOK {
		t.Fatalf("the timeline -> %d: %s", code, raw)
	}
	if strings.Contains(raw, "\"subject\"") || strings.Contains(raw, "\"times\"") {
		t.Errorf("the timeline grew a record: %s", raw)
	}
}

func TestAReaderWithoutScopeOnEveryTargetCannotDownloadTheRecord(t *testing.T) {
	f := newEngineFixture(t)
	f.memory.PutGroup(domain.Group{ID: "site-a", Name: "Site A", Type: "site", Path: "site-a"})
	f.memory.PutMembership(domain.GroupMembership{ID: "m1", GroupID: "site-a", ResourceID: engineNode})
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	run := f.startBuiltin(domain.BuiltinServiceRestart, "kv-drsvc-ok.service")

	engine := f.server.access
	role := engine.PutRole(access.Role{ID: "record-reader", Name: "Reader", Permissions: []access.Permission{
		{Resource: "runbook-runs", Action: "read"}, {Resource: "services", Action: "read"}, {Resource: "resources", Action: "read"},
	}})
	scope := engine.PutScope(access.Scope{ID: "far", Name: "Far", Paths: []string{"site-b"}})
	engine.PutBinding(access.Binding{ID: "b-far", SubjectID: "dave", RoleID: role.ID, ScopeID: scope.ID})

	if code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/runbook-runs/"+run.ID+"/record", "dave", "site-b", "")); code != http.StatusNotFound {
		t.Errorf("a reader with no scope on the node read the record: %d %s", code, raw)
	}
	// And the proposal, which carries the same evidence, is hidden too.
	if code, raw := send(f.handler, asSubject(http.MethodGet,
		"/api/v1/resources/"+engineNode+"/service-recovery?service=kv-drsvc-ok.service", "dave", "site-b", "")); code != http.StatusForbidden {
		t.Errorf("a reader with no scope on the node read the proposal: %d %s", code, raw)
	}
}

// The proposal is a read and needs only the grant to read.
