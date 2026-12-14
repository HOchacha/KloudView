package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// sample posts a metric sample for the fixture's node with these values.
func (f *serviceFixture) sample(values string) {
	f.t.Helper()
	body := `{"resourceId":"` + f.agent.Agent.NodeID + `","cpu":5,"values":{` + values + `}}`
	if got := f.call(http.MethodPost, "/api/v1/agents/"+f.agent.Agent.ID+"/metrics", body); got.Code != http.StatusAccepted {
		f.t.Fatalf("sample = %d %s", got.Code, got.Body.String())
	}
}

type watchRow struct {
	RuleName, Kind, Metric, Target, State string
	Firing                                bool
}

func (f *serviceFixture) watches() []watchRow {
	f.t.Helper()
	got := f.call(http.MethodGet, "/api/v1/resources/"+f.agent.Agent.NodeID+"/watches", "")
	var body struct{ Items []watchRow }
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil || got.Code != http.StatusOK {
		f.t.Fatalf("watches = %d %s", got.Code, got.Body.String())
	}
	return body.Items
}

// The agent cannot read /home: its unit hides it and init's root is refused.
// A rule on nfs_home shows unreadable on that node, and the readings that
// arrive without nfs_home neither raise its alert nor resolve one already
// firing from before /home became unreadable.
func TestARuleOnAnUnreadableMountShowsUnreadableAndNeitherFiresNorResolves(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(`{"name":"Home NFS full","metric":"nfs_home","operator":">","threshold":90,"duration":"0s","severity":"critical","enabled":true}`)
	f.rule(`{"name":"Export full","metric":"nfs_export","operator":">","threshold":90,"duration":"0s","severity":"warning","enabled":true}`)

	f.sample(`"nfs_home":95,"nfs_export":40`)
	if got := f.alerts()[""]; got.Status != "firing" || got.Name != "Home NFS full" {
		t.Fatalf("while /home was read: alerts %+v, want Home NFS full firing", f.alerts())
	}

	f.inventory(`"mounts":[{"path":"/"},{"path":"/home"},{"path":"/export"}],"unreadable":[{"path":"/home","readings":["nfs_home"]}]`)
	f.sample(`"nfs_export":40`)
	f.sample(`"nfs_export":40`)
	alerts := f.alerts()
	if len(alerts) != 1 || alerts[""].Name != "Home NFS full" || alerts[""].Status != "firing" {
		t.Fatalf("after /home became unreadable: alerts %+v, want Home NFS full still firing", alerts)
	}

	rows := f.watches()
	if len(rows) != 1 {
		t.Fatalf("watches = %+v, want one row for the nfs_home rule", rows)
	}
	want := watchRow{RuleName: "Home NFS full", Kind: "metric", Metric: "nfs_home", Target: "/home", State: "unreadable", Firing: true}
	if rows[0] != want {
		t.Fatalf("watches = %+v, want %+v", rows[0], want)
	}
}

// Every agent in production predates the list. An inventory without it lists
// no mount as unreadable, so a disk rule fires as it always has.
func TestAnInventoryWithoutTheUnreadableListLeavesMetricRulesAsTheyWere(t *testing.T) {
	f := newServiceFixture(t)
	f.rule(`{"name":"Root full","metric":"fs_root","operator":">","threshold":90,"duration":"0s","severity":"critical","enabled":true}`)
	f.inventory(`"mounts":[{"path":"/"}]`)
	f.sample(`"fs_root":95`)
	if got := f.alerts()[""]; got.Status != "firing" || got.Name != "Root full" {
		t.Fatalf("alerts = %+v, want Root full firing", f.alerts())
	}
	if rows := f.watches(); len(rows) != 0 {
		t.Fatalf("watches = %+v, want none", rows)
	}
}
