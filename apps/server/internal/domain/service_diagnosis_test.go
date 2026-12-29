package domain

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// What an operator reads of a diagnosis: the verdict, the sentence above it,
// and the facts under it. Every test below asserts those three and never a
// field only the rules use.

// evidenceFacts is the fact keys a verdict rests on, which is how a test says
// which rule decided it without reading the table.
func evidenceFacts(result ServiceDiagnosisResult) []string {
	keys := make([]string, 0, len(result.Evidence))
	for _, item := range result.Evidence {
		keys = append(keys, item.Fact)
	}
	return keys
}

func hasFact(result ServiceDiagnosisResult, fact string) bool {
	return slices.Contains(evidenceFacts(result), fact)
}

// detailFor is the plain words one fact carries.
func detailFor(result ServiceDiagnosisResult, fact string) string {
	for _, item := range result.Evidence {
		if item.Fact == fact {
			return item.Detail
		}
	}
	return ""
}

func wantVerdict(t *testing.T, result ServiceDiagnosisResult, verdict ServiceDiagnosis) {
	t.Helper()
	if result.Verdict != verdict {
		t.Fatalf("the verdict is %s, expected %s; the summary said %q and the facts were %v",
			result.Verdict, verdict, result.Summary, evidenceFacts(result))
	}
	if len(result.Evidence) == 0 {
		t.Fatalf("%s carries no evidence; a verdict with nothing under it is a bug", verdict)
	}
	if strings.TrimSpace(result.Summary) == "" {
		t.Fatalf("%s carries no summary", verdict)
	}
}

// ---- every verdict, from the real capture ----

func TestAServiceThatIsUpReadsRunning(t *testing.T) {
	result := DiagnoseService(fixtureFacts(t, "ssh.service"))
	wantVerdict(t, result, DiagnosisRunning)
	// A service that is up but flapping has to be visible, so the restart
	// count travels under the verdict either way.
	if !hasFact(result, FactKeyServiceRestarts) {
		t.Errorf("running does not carry the restart count: %v", evidenceFacts(result))
	}
	if !hasFact(result, FactKeyServiceActiveSince) {
		t.Errorf("running does not say since when: %v", evidenceFacts(result))
	}
}

// systemd recorded a failure for the last run, so the verdict names one.
func TestAServiceSystemdRecordedAFailureForReadsFailed(t *testing.T) {
	result := DiagnoseService(fixtureFacts(t, "kv-drsvc-flap.service"))
	wantVerdict(t, result, DiagnosisFailed)
	if !hasFact(result, FactKeyServiceResult) {
		t.Fatalf("failed does not name what systemd recorded: %v", evidenceFacts(result))
	}
	if !strings.Contains(detailFor(result, FactKeyServiceResult), "exit-code") {
		t.Errorf("the evidence does not name the failure systemd recorded: %q", detailFor(result, FactKeyServiceResult))
	}
	if result.DownSince == nil {
		t.Error("the capture says when it went inactive, so downSince must carry it")
	}
}

// A unit systemd has restarted over and over, measured: nine restarts and
// activating/auto-restart.
func TestAServiceSystemdKeepsRestartingReadsCrashLoop(t *testing.T) {
	result := DiagnoseService(fixtureFacts(t, "kv-drsvc-loop.service"))
	wantVerdict(t, result, DiagnosisCrashLoop)
	if !hasFact(result, FactKeyServiceRestarts) {
		t.Fatalf("a crash loop does not name the restart count: %v", evidenceFacts(result))
	}
	if !strings.Contains(detailFor(result, FactKeyServiceRestarts), "9") {
		t.Errorf("the evidence does not carry the nine restarts the host reported: %q", detailFor(result, FactKeyServiceRestarts))
	}
}

// The one case the service's own properties cannot answer. kv-drsvc-dep was
// refused a start because kv-drsvc-base failed, and reads exactly as a service
// somebody stopped: only base's own state tells them apart.
func TestAServiceWaitingOnSomethingThatFailedReadsDependencyDown(t *testing.T) {
	result := DiagnoseService(fixtureFacts(t, "kv-drsvc-dep.service"))
	wantVerdict(t, result, DiagnosisDependencyDown)
	if !hasFact(result, FactKeyDependencyState) {
		t.Fatalf("dependency-down does not name the dependency: %v", evidenceFacts(result))
	}
	if !strings.Contains(detailFor(result, FactKeyDependencyState), "kv-drsvc-base.service") {
		t.Errorf("the evidence does not name the unit that is down: %q", detailFor(result, FactKeyDependencyState))
	}
}

// The same unit, with the dependency up, is a service somebody stopped. The
// properties did not change; only the dependency's state did. This is the pair
// that pins the limit.
func TestTheDependencyStateIsTheOnlyThingThatTellsBlockedFromStopped(t *testing.T) {
	blocked := fixtureFacts(t, "kv-drsvc-dep.service")
	if got := DiagnoseService(blocked).Verdict; got != DiagnosisDependencyDown {
		t.Fatalf("with the dependency down the verdict is %s", got)
	}
	// Bring the required unit up and change nothing else at all.
	recovered := blocked
	recovered.Dependencies = slices.Clone(blocked.Dependencies)
	for index, dependency := range recovered.Dependencies {
		if dependency.Name == "kv-drsvc-base.service" {
			recovered.Dependencies[index] = DependencyState{Kind: "service", Name: dependency.Name, State: string(ServiceActive)}
		}
	}
	result := DiagnoseService(recovered)
	wantVerdict(t, result, DiagnosisStopped)
	if blocked.Service.State != recovered.Service.State || blocked.Service.Runtime.Result != recovered.Service.Runtime.Result {
		t.Fatal("the two readings differ in the service's own properties, so the test is not pinning the limit")
	}
}

// A service stopped on purpose is never read as a failure, and the evidence
// says in plain words both of the things systemd does and does not record.
func TestAServiceStoppedOnPurposeReadsStoppedAndSaysWhatSystemdCannotTell(t *testing.T) {
	result := DiagnoseService(fixtureFacts(t, "kv-drsvc-ok.service"))
	wantVerdict(t, result, DiagnosisStopped)
	if result.Verdict == DiagnosisFailed {
		t.Fatal("a deliberate stop was read as a failure")
	}
	words := strings.ToLower(detailFor(result, FactKeyServiceResult))
	if !strings.Contains(words, "no failure") {
		t.Errorf("the evidence does not say systemd recorded no failure: %q", words)
	}
	if !strings.Contains(words, "who stopped") {
		t.Errorf("the evidence does not say systemd does not record who stopped it: %q", words)
	}
}

// A node whose disk or memory is at its limit cannot be recovered by
// restarting anything, so it outranks every verdict that names the service.
func TestANodeAtItsLimitReadsResourceExhaustedAboveACrashLoop(t *testing.T) {
	facts := fixtureFacts(t, "kv-drsvc-loop.service")
	facts.Resources = []ResourcePressure{{
		Kind: "disk", Metric: DiagnosisDiskMetric, Value: 100, Threshold: ResourceExhaustedPercent,
		ObservedAt: fixtureNow.Add(-10 * time.Second), AgeSeconds: 10,
	}}
	result := DiagnoseService(facts)
	wantVerdict(t, result, DiagnosisResourceExhausted)
	if !hasFact(result, FactKeyDiskSpace) {
		t.Fatalf("resource-exhausted does not name the reading: %v", evidenceFacts(result))
	}
	// The loop is still a fact, under a verdict that names its cause.
	if !hasFact(result, FactKeyServiceRestarts) {
		t.Errorf("the restart count was dropped when the node ran out of disk: %v", evidenceFacts(result))
	}
}

func TestEachResourceReadingHasItsOwnFactAndNoneIsInvented(t *testing.T) {
	for _, reading := range []struct{ kind, metric, fact string }{
		{"disk", DiagnosisDiskMetric, FactKeyDiskSpace},
		{"inodes", DiagnosisInodeMetric, FactKeyDiskInodes},
		{"memory", DiagnosisMemoryMetric, FactKeyMemory},
	} {
		if _, ok := LookupMetric(reading.metric); !ok {
			t.Fatalf("%s is not a reading the product collects", reading.metric)
		}
		facts := fixtureFacts(t, "kv-drsvc-ok.service")
		facts.Resources = []ResourcePressure{{Kind: reading.kind, Metric: reading.metric, Value: 99.5, Threshold: ResourceExhaustedPercent, ObservedAt: fixtureNow}}
		if result := DiagnoseService(facts); !hasFact(result, reading.fact) {
			t.Errorf("%s does not carry %s: %v", reading.metric, reading.fact, evidenceFacts(result))
		}
	}
}

// ---- silence is never a verdict ----

func TestFactsTooOldToSpeakForNowReadUnknown(t *testing.T) {
	facts := fixtureFacts(t, "kv-drsvc-flap.service")
	facts.InventoryAt = fixtureNow.Add(-DefaultInventoryMaxAge - time.Minute)
	result := DiagnoseService(facts)
	wantVerdict(t, result, DiagnosisUnknown)
	if !hasFact(result, FactKeyInventoryAge) {
		t.Fatalf("a stale reading does not say so: %v", evidenceFacts(result))
	}
	if len(result.Unknowns) == 0 {
		t.Error("nothing names what could not be read, so silence could be read as everything being fine")
	}
}

func TestANodeThatReportedNothingReadsUnknown(t *testing.T) {
	facts := ServiceFacts{Now: fixtureNow, NodeID: "node-01", Service: NodeService{Name: "nginx.service"}}
	result := DiagnoseService(facts)
	wantVerdict(t, result, DiagnosisUnknown)
	if result.Verdict == DiagnosisStopped || result.Verdict == DiagnosisRunning {
		t.Fatal("a node that said nothing was given a verdict about the service")
	}
}

func TestAnAgentThatHasGoneQuietReadsUnknown(t *testing.T) {
	facts := fixtureFacts(t, "kv-drsvc-flap.service")
	facts.AgentSeenAt = fixtureNow.Add(-10 * time.Minute)
	result := DiagnoseService(facts)
	wantVerdict(t, result, DiagnosisUnknown)
	if !hasFact(result, FactKeyAgentLastSeen) {
		t.Fatalf("a quiet agent is not named: %v", evidenceFacts(result))
	}
}

func TestAServiceTheNodeWouldNotGradeReadsUnknown(t *testing.T) {
	facts := fixtureFacts(t, "kv-drsvc-ok.service")
	facts.Service.State = ServiceStateUnknown
	wantVerdict(t, DiagnoseService(facts), DiagnosisUnknown)
}

// Finding 6: systemd releases a cleanly stopped unit nothing references, so it
// vanishes from the node's list. A confirmed service that disappears is
// stopped, and the evidence says the two cannot be told apart.
func TestAConfirmedServiceTheNodeNoLongerListsReadsStopped(t *testing.T) {
	facts := fixtureFacts(t, "kv-drsvc-static.service")
	if facts.Service.State != ServiceAbsent {
		t.Fatalf("the capture no longer shows a released unit as absent: it is %s", facts.Service.State)
	}
	facts.Service.Confirmed, facts.Service.Missing = true, true
	facts.Confirmed = true
	result := DiagnoseService(facts)
	wantVerdict(t, result, DiagnosisStopped)
	if !hasFact(result, FactKeyServiceMissing) {
		t.Fatalf("the verdict does not say the node no longer lists it: %v", evidenceFacts(result))
	}
	words := strings.ToLower(detailFor(result, FactKeyServiceMissing))
	if !strings.Contains(words, "no longer") || !strings.Contains(words, "releases") {
		t.Errorf("the evidence does not say systemd releases a cleanly stopped unit nothing references: %q", words)
	}
}

// Nobody has ever said this service was there, so nothing may claim it is
// stopped. "Not installed" and "stopped and released" read the same from the
// list alone.
func TestAServiceNobodyConfirmedAndTheNodeDoesNotListReadsUnknown(t *testing.T) {
	facts := fixtureFacts(t, "kv-drsvc-static.service")
	result := DiagnoseService(facts)
	wantVerdict(t, result, DiagnosisUnknown)
	if !hasFact(result, FactKeyServiceAbsent) {
		t.Fatalf("the verdict does not say the node does not list it: %v", evidenceFacts(result))
	}
}

// ---- what the evidence carries ----

func TestEveryPieceOfEvidenceSaysWhereItCameFromAndWhen(t *testing.T) {
	facts := fixtureFacts(t, "kv-drsvc-flap.service")
	facts.Resources = []ResourcePressure{{Kind: "memory", Metric: DiagnosisMemoryMetric, Value: 99.9, Threshold: ResourceExhaustedPercent, ObservedAt: fixtureNow.Add(-time.Second), AgeSeconds: 1}}
	for _, result := range []ServiceDiagnosisResult{DiagnoseService(facts), DiagnoseService(fixtureFacts(t, "ssh.service"))} {
		for _, item := range result.Evidence {
			switch item.Origin {
			case OriginInventory, OriginMetrics, OriginHeartbeat, OriginOperator:
			default:
				t.Errorf("%s came from %q, which is not an origin the engine reads", item.Fact, item.Origin)
			}
			if item.ObservedAt.IsZero() {
				t.Errorf("%s carries no observation time", item.Fact)
			}
			if strings.TrimSpace(item.Detail) == "" {
				t.Errorf("%s carries no plain words", item.Fact)
			}
			if !slices.Contains(ServiceDiagnosisFactKeys(), item.Fact) {
				t.Errorf("%s is not one of the facts a diagnosis reads", item.Fact)
			}
		}
	}
}

// A systemd timestamp is the node's clock. It is shown and labelled as the
// node's, and nothing compares it with the server's to decide a verdict.
func TestASystemdTimestampIsLabelledAsTheNodesOwnClock(t *testing.T) {
	result := DiagnoseService(fixtureFacts(t, "kv-drsvc-flap.service"))
	for _, item := range result.Evidence {
		if item.Fact == FactKeyServiceInactiveSince {
			if item.NodeClock == nil {
				t.Fatal("the inactive-since fact carries no node clock")
			}
			if !strings.Contains(strings.ToLower(item.Detail), "node") {
				t.Errorf("the words do not say the time is the node's own: %q", item.Detail)
			}
			return
		}
	}
	t.Fatalf("the capture says when it went inactive and the evidence does not: %v", evidenceFacts(result))
}

// Finding 8: a unit that never ran reports no inactiveEnterAt, so the record
// has to say so rather than show a zero.
func TestAServiceThatNeverRanSaysSystemdReportsNoTime(t *testing.T) {
	result := DiagnoseService(fixtureFacts(t, "kv-drsvc-dep.service"))
	if result.DownSince != nil {
		t.Fatalf("the capture reports no inactiveEnterAt for it and downSince is %s", result.DownSince)
	}
	if !slices.ContainsFunc(result.Unknowns, func(unknown string) bool { return strings.Contains(unknown, "no time") }) {
		t.Errorf("nothing says systemd reports no time for this: %v", result.Unknowns)
	}
}

// A container row carries none of the five properties, so its diagnosis rests
// on fewer facts and says so.
func TestAContainerSaysItHasFewerFactsRatherThanGuessing(t *testing.T) {
	facts := fixtureFacts(t, "kv-drsvc-ok.service")
	facts.Service.Kind = ServiceContainer
	facts.Service.Runtime = ServiceRuntime{}
	result := DiagnoseService(facts)
	if !hasFact(result, FactKeyContainerDetail) {
		t.Fatalf("a container's diagnosis does not say it has fewer facts: %v", evidenceFacts(result))
	}
}

// ---- dependencies ----

// The order is the order to recover in: the thing at the bottom of the chain
// first, because that is the first thing that is not up.
func TestDependenciesComeBackInTheOrderTheyHaveToBeRecoveredIn(t *testing.T) {
	graph := ServiceGraph{ServicesKnown: true, MountsKnown: true, Mounts: map[string]bool{}, Services: map[string]NodeService{
		"app.service":        {Name: "app.service", State: ServiceInactive, DependsOn: []string{"api.service"}},
		"api.service":        {Name: "api.service", State: ServiceInactive, DependsOn: []string{"postgresql.service"}},
		"postgresql.service": {Name: "postgresql.service", State: ServiceFailed, DependsOn: []string{}},
	}}
	order, cycle := ResolveDependencies(graph.Services["app.service"], graph)
	if len(cycle) != 0 {
		t.Fatalf("a chain was reported as a cycle: %v", cycle)
	}
	names := make([]string, 0, len(order))
	for _, dependency := range order {
		names = append(names, dependency.Name)
	}
	want := []string{"postgresql.service", "api.service"}
	if !slices.Equal(names, want) {
		t.Fatalf("the recovery order is %v, expected %v", names, want)
	}
	if !order[0].Down {
		t.Error("the failed database at the bottom of the chain is not marked down")
	}
}

// A requires B and B requires A is a real case. It is reported as a cycle,
// naming the units in it, and nothing loops or silently drops a unit.
func TestADependencyCycleIsReportedAsACycle(t *testing.T) {
	graph := ServiceGraph{ServicesKnown: true, MountsKnown: true, Mounts: map[string]bool{}, Services: map[string]NodeService{
		"a.service": {Name: "a.service", State: ServiceInactive, DependsOn: []string{"b.service"}},
		"b.service": {Name: "b.service", State: ServiceInactive, DependsOn: []string{"a.service"}},
	}}
	order, cycle := ResolveDependencies(graph.Services["a.service"], graph)
	if len(cycle) == 0 {
		t.Fatal("a cycle was not reported as one")
	}
	if !slices.Contains(cycle, "a.service") || !slices.Contains(cycle, "b.service") {
		t.Errorf("the cycle does not name both units: %v", cycle)
	}
	// It falls back to the reported order rather than dropping anything.
	if len(order) == 0 {
		t.Fatal("the cycle dropped every dependency")
	}
	if order[0].Name != "b.service" {
		t.Errorf("the fallback is not the order the node reported: %v", order[0].Name)
	}
}

// A required unit the node did not report is unknown. Reading it as down would
// send an operator at a unit nobody said anything about.
func TestARequiredUnitTheNodeDidNotReportIsUnknownAndNotDown(t *testing.T) {
	facts := fixtureFacts(t, "kv-drsvc-dep.service")
	for _, dependency := range facts.Dependencies {
		if dependency.Name != "sysinit.target" {
			continue
		}
		if dependency.Down {
			t.Error("a target the node's service list does not carry was read as down")
		}
		if dependency.State != DependencyStateUnknown {
			t.Errorf("it is %q rather than unknown", dependency.State)
		}
		return
	}
	t.Fatalf("the capture's Requires= no longer carries sysinit.target: %v", facts.Service.DependsOn)
}

// The walk is capped, so a graph somebody built wrong cannot make the server
// walk for ever.
func TestTheDependencyWalkStopsAtItsDepthCap(t *testing.T) {
	graph := ServiceGraph{ServicesKnown: true, MountsKnown: true, Mounts: map[string]bool{}, Services: map[string]NodeService{}}
	for index := range 20 {
		name := "unit-" + string(rune('a'+index)) + ".service"
		next := "unit-" + string(rune('a'+index+1)) + ".service"
		graph.Services[name] = NodeService{Name: name, State: ServiceInactive, DependsOn: []string{next}}
	}
	order, _ := ResolveDependencies(graph.Services["unit-a.service"], graph)
	if len(order) > MaxDependencyDepth {
		t.Fatalf("the walk went %d deep, past the cap of %d", len(order), MaxDependencyDepth)
	}
}

// A mount the node reports nothing about is unknown; one it reports as absent
// from a complete list is down.
func TestAMountItNeedsIsReadFromTheNodesOwnMountList(t *testing.T) {
	service := NodeService{Name: "app.service", State: ServiceInactive, NeedsMounts: []string{"/var/lib/app"}}
	known := ServiceGraph{ServicesKnown: true, Services: map[string]NodeService{}, MountsKnown: true, Mounts: map[string]bool{"/srv": true}}
	order, _ := ResolveDependencies(service, known)
	if len(order) != 1 || order[0].Kind != "mount" || !order[0].Down {
		t.Fatalf("a mount missing from a known list is not down: %+v", order)
	}
	silent := ServiceGraph{ServicesKnown: true, Services: map[string]NodeService{}}
	order, _ = ResolveDependencies(service, silent)
	if len(order) != 1 || order[0].Down {
		t.Fatalf("a mount nobody reported was read as down: %+v", order)
	}
}
