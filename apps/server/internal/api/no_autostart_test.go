package api

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A run begins because a person asked for one. Nothing in the product starts
// one: not a failed service, not an alert, not the sweep, not a heartbeat.
// There are two tests because they fail for different reasons. The first says
// no run appears while the product does everything it does on its own. The
// second says there is no code path by which one could, so a future change
// that adds one fails here rather than in production.

// A fleet with a failed service, an alert rule watching it, and every timer
// the server runs on its own: the sweep, the heartbeat, and the rule
// evaluation. No run appears.
func TestNothingStartsARecoveryByItself(t *testing.T) {
	f := newEngineFixture(t)
	f.memory.PutAlertRule(domain.AlertRule{
		ID: "rule-service", Name: "The gateway is down", Enabled: true, Kind: domain.RuleKindService,
		Units: []string{"kv-drsvc-ok.service"}, Severity: "critical", Duration: "0s",
	})
	// The node reports the service failed, over and over, exactly as a host in
	// trouble does.
	for range 3 {
		f.reportNode([]string{"kv-drsvc-ok.service"}, nil, recoveryUnit{
			name: "kv-drsvc-ok.service", active: "failed", sub: "failed", result: "exit-code",
			unitFileState: "enabled", restarts: restartCount(0), inactiveEnterAt: time.Now().UTC().Format(time.RFC3339),
		})
		f.beat()
		f.server.evaluateWatchRules("agent-01", time.Now().UTC())
	}
	// And the engine's own sweep turns, which is what moves every live run.
	f.server.ResumeRunbookRuns(t.Context())

	// The product noticed: there is an alert. And it did nothing about it.
	alerts := 0
	for _, alert := range f.memory.ListAlerts() {
		if alert.Status == "firing" {
			alerts++
		}
	}
	if alerts == 0 {
		t.Fatal("the product did not even notice the failed service, so this test proves nothing")
	}
	runs, err := f.runs.ListRuns(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 0 {
		t.Fatalf("%d runs started without anybody asking: %s", len(runs), runs[0].RunbookName)
	}
	// Nor did anything reach a host.
	if operation, ok := f.memory.ClaimOperation(engineNode); ok {
		t.Fatalf("%s was sent to the node without anybody asking", operation.Type)
	}
}

// And there is no path by which it could: every caller of CreateRun in the
// whole api package is a handler behind a POST a person made.
//
// There are two, and both are a person asking:
//
//   - createRunbookRun, behind POST /api/v1/runbook-runs.
//   - startFailover, behind POST /api/v1/protection-groups/{id}/failover, which
//     additionally refuses unless a declaration two people have been through
//     authorises it. It is a stricter door than the first, not a looser one.
//
// Anything else fails this, which is the point: a scheduler, a readiness job,
// an alert rule or a retry loop that reached CreateRun would be the product
// starting a recovery nobody asked for.
func TestEveryCallerOfCreateRunIsARequestHandler(t *testing.T) {
	handlers := map[string]bool{"createRunbookRun": true, "startFailover": true}
	callers := map[string][]string{}
	set := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(set, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			function, ok := node.(*ast.FuncDecl)
			if !ok {
				return true
			}
			ast.Inspect(function.Body, func(inner ast.Node) bool {
				call, ok := inner.(*ast.CallExpr)
				if !ok {
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || selector.Sel.Name != "CreateRun" {
					return true
				}
				where := fmt.Sprintf("%s in %s", function.Name.Name, name)
				callers[function.Name.Name] = append(callers[function.Name.Name], where)
				return true
			})
			return true
		})
	}
	if len(callers) == 0 {
		t.Fatal("no caller of CreateRun was found at all; the test is reading the wrong thing")
	}
	for caller, places := range callers {
		if !handlers[caller] {
			t.Errorf("%s calls CreateRun: %v; a run begins because a person asked, so the only callers are the "+
				"request handlers %v", caller, places, sortedHandlerNames(handlers))
		}
	}
	// A rename must not quietly empty the allow list and leave this passing
	// over nothing.
	for handler := range handlers {
		if _, found := callers[handler]; !found {
			t.Errorf("%s does not call CreateRun any more; this test is allowing a name that is no longer there",
				handler)
		}
	}
}

func sortedHandlerNames(handlers map[string]bool) []string {
	names := make([]string, 0, len(handlers))
	for name := range handlers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// The allow list belongs to the agent. The server reads it and has no path to
// change it: it never appears on the left of an assignment, in a map write, or
// in anything the server sends back to an agent. A future change that tried to
// widen a host's allow list from here fails this.
func TestTheServerHasNoPathToChangeAHostsAllowList(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	const reader = "readAllowedServices"
	set := token.NewFileSet()
	touching := map[string]string{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(set, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			function, ok := node.(*ast.FuncDecl)
			if !ok {
				return true
			}
			ast.Inspect(function.Body, func(inner ast.Node) bool {
				if literal, ok := inner.(*ast.BasicLit); ok && literal.Value == `"allowedServices"` {
					touching[function.Name.Name] = name
				}
				return true
			})
			return true
		})
	}
	if _, found := touching[reader]; !found {
		t.Fatalf("%s does not read the allow list at all; the test is reading the wrong thing", reader)
	}
	for function, where := range touching {
		if function != reader {
			t.Errorf("%s in %s touches the host's allow list; the server only ever reads it, in %s", function, where, reader)
		}
	}
}

// The proposal is a read. It is registered read-only, so a request that
// reaches it can be told apart from one that changes something.
func TestTheProposalIsRegisteredAsARead(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil, stoppedUnit())
	// Only GET answers; nothing may be posted to it.
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		code, _ := send(f.handler, asSubject(method,
			"/api/v1/resources/"+engineNode+"/service-recovery?service=kv-drsvc-ok.service", "alice", "", "{}"))
		if code == http.StatusOK {
			t.Errorf("%s on the proposal was answered", method)
		}
	}
}
