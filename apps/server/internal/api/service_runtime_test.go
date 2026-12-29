package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// What the node's agent reports about a unit beyond the four columns
// list-units prints, and what the services list every console already reads
// does with it. Absent has to stay absent: a count nobody sent is not a count
// of zero, and an operator reading "0 restarts" would otherwise be reading
// silence.

// recoveryUnit is one service row as the node's agent reports it, including
// the five systemd properties this product now reads.
type recoveryUnit struct {
	name, active, sub, result, unitFileState string
	restarts                                 *int
	activeEnterAt, inactiveEnterAt           string
	dependsOn, needsMounts                   []string
	database                                 string
	// undescribed is a unit the agent listed but did not look up: a oneshot, a
	// transient unit, a unit file that is gone. A real agent sends it with a
	// null dataPaths and no unreadable reason, which is a different row from
	// an empty dataPaths, and the four columns are all it carries.
	undescribed bool
}

func (u recoveryUnit) row() string {
	fields := []string{
		fmt.Sprintf("%q:%q", "name", u.name),
		`"kind":"unit"`, `"load":"loaded"`,
		fmt.Sprintf("%q:%q", "active", u.active),
		fmt.Sprintf("%q:%q", "sub", u.sub),
	}
	if u.undescribed {
		fields = append(fields, `"dataPaths":null`)
	} else {
		fields = append(fields,
			`"dataPaths":[]`, `"configPaths":[]`,
			`"dependsOn":`+jsonStrings(u.dependsOn),
			`"needsMounts":`+jsonStrings(u.needsMounts))
	}
	if u.result != "" {
		fields = append(fields, fmt.Sprintf("%q:%q", "result", u.result))
	}
	if u.unitFileState != "" {
		fields = append(fields, fmt.Sprintf("%q:%q", "unitFileState", u.unitFileState))
	}
	if u.restarts != nil {
		fields = append(fields, fmt.Sprintf(`"restarts":%d`, *u.restarts))
	}
	if u.activeEnterAt != "" {
		fields = append(fields, fmt.Sprintf("%q:%q", "activeEnterAt", u.activeEnterAt))
	}
	if u.inactiveEnterAt != "" {
		fields = append(fields, fmt.Sprintf("%q:%q", "inactiveEnterAt", u.inactiveEnterAt))
	}
	if u.database != "" {
		fields = append(fields, fmt.Sprintf("%q:%q", "database", u.database))
	}
	return "{" + strings.Join(fields, ",") + "}"
}

func jsonStrings(values []string) string {
	body, _ := json.Marshal(values)
	if values == nil {
		return "[]"
	}
	return string(body)
}

func restartCount(count int) *int { return &count }

// report posts one inventory as the node's agent: the units, the mounts the
// node has, and the allow list the agent holds. allowed is nil for an agent
// that does not report one at all. It heartbeats first and tags the report
// with the token it was given, as a real agent does, so the engine can tell a
// reading collected after an action from one collected before it.
func (f *engineFixture) reportNode(allowed []string, mounts []string, units ...recoveryUnit) {
	f.t.Helper()
	token := f.beat().FactsToken
	rows := make([]string, 0, len(units))
	for _, unit := range units {
		rows = append(rows, unit.row())
	}
	mountRows := make([]string, 0, len(mounts))
	for _, path := range mounts {
		mountRows = append(mountRows, fmt.Sprintf(`{"path":%q}`, path))
	}
	body := fmt.Sprintf(`{"hostname":%q,"services":[%s],"mounts":[%s]`, engineNode, strings.Join(rows, ","), strings.Join(mountRows, ","))
	if allowed != nil {
		body += `,"allowedServices":` + jsonStrings(allowed)
	}
	body += "}"
	if recorder := f.agentCall(http.MethodPost, "/api/v1/agents/agent-01/inventory", body, token); recorder.Code != http.StatusOK {
		f.t.Fatalf("inventory -> %d %s", recorder.Code, recorder.Body.String())
	}
}

// stopped is a service somebody stopped: inactive, no failure recorded.
func stoppedUnit() recoveryUnit {
	return recoveryUnit{
		name: "kv-drsvc-ok.service", active: "inactive", sub: "dead", result: "success",
		unitFileState: "enabled", restarts: restartCount(0),
		activeEnterAt:   "2026-12-29T11:39:25Z",
		inactiveEnterAt: "2026-12-29T11:39:36Z",
	}
}

// ---- the services list carries the facts ----

// The five properties ride on the list the console already reads, and absent
// is absent rather than a zero.
func TestTheServicesListCarriesTheSystemdPropertiesAndAbsentStaysAbsent(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode([]string{"kv-drsvc-ok.service"}, nil,
		stoppedUnit(),
		// A unit the node described without any of the five, as an older agent
		// and a container row both do.
		recoveryUnit{name: "quiet.service", active: "inactive", sub: "dead"},
	)
	code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/resources/"+engineNode+"/services", "alice", "", ""))
	if code != http.StatusOK {
		t.Fatalf("the services list -> %d: %s", code, raw)
	}
	var body struct {
		Items []domain.NodeService `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	seen := map[string]domain.NodeService{}
	for _, service := range body.Items {
		seen[service.Name] = service
	}
	stopped, ok := seen["kv-drsvc-ok.service"]
	if !ok {
		t.Fatalf("the list does not carry the unit: %s", raw)
	}
	if !stopped.Runtime.Reported {
		t.Fatal("the unit's properties were not read")
	}
	if stopped.Runtime.Restarts == nil || *stopped.Runtime.Restarts != 0 {
		t.Errorf("the restart count reads %v", stopped.Runtime.Restarts)
	}
	if stopped.Runtime.Result != "success" || stopped.Runtime.UnitFileState != "enabled" {
		t.Errorf("the properties read %+v", stopped.Runtime)
	}
	if stopped.Runtime.InactiveEnterAt == nil {
		t.Error("the node said when it went inactive and the list does not carry it")
	}
	quiet := seen["quiet.service"]
	if quiet.Runtime.Reported {
		t.Error("a unit the node said nothing about reads as reported")
	}
	// Nobody said zero. A count nobody sent is not a count of zero.
	if quiet.Runtime.Restarts != nil {
		t.Errorf("a restart count nobody sent reads %d", *quiet.Runtime.Restarts)
	}
}

// A value outside a closed vocabulary is read as not reported, never passed
// through, exactly as the other closed vocabularies are.
func TestAValueOutsideAClosedVocabularyIsDropped(t *testing.T) {
	f := newEngineFixture(t)
	f.reportNode(nil, nil, recoveryUnit{
		name: "odd.service", active: "inactive", sub: "dead",
		result: "banana", unitFileState: "lovely", restarts: restartCount(2),
	})
	code, raw := send(f.handler, asSubject(http.MethodGet, "/api/v1/resources/"+engineNode+"/services", "alice", "", ""))
	if code != http.StatusOK {
		t.Fatalf("the services list -> %d: %s", code, raw)
	}
	var body struct {
		Items []domain.NodeService `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	for _, service := range body.Items {
		if service.Name != "odd.service" {
			continue
		}
		if service.Runtime.Result != "" || service.Runtime.UnitFileState != "" {
			t.Fatalf("a value outside the vocabulary was passed through: %+v", service.Runtime)
		}
		// The row did carry one readable property, so it was described.
		if !service.Runtime.Reported {
			t.Error("a row that carried a restart count reads as not reported")
		}
		return
	}
	t.Fatalf("the list does not carry the unit: %s", raw)
}
