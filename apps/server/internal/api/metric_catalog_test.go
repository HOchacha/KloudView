package api

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// A rule names a fixed reading or one instance of a per-mount, per-disk or
// per-NIC family; anything else is a typo that would never fire.
func TestARuleNamesOnlyACatalogReading(t *testing.T) {
	rule := func(metric string, threshold float64) domain.AlertRule {
		return domain.AlertRule{Name: "r", Metric: metric, Operator: ">", Threshold: threshold, Duration: "1m", Severity: "warning"}
	}
	for _, metric := range []string{
		"cpu", "swap", "cpu_iowait", "fs_max", "inode_max", "disk_util_max", "nfs_stalled",
		"link_down", "ntp_synced", "ntp_maxerror_ms", "oom_kills",
		"fs_root", "fs_var_lib_mysql", "inode_root", "nfs_mnt_primary", "disk_util_sda",
		"link_eth0", "nic_errors_eno1", "nic_drops_eno1", "net_rx_eth0", "net_tx_bond0",
		"net_util_eth0", "link_speed_eth0",
		"fs_" + strings.Repeat("a", domain.ReadingNameMaxLength-3),
	} {
		if err := validateAlertRule(rule(metric, 0)); err != nil {
			t.Errorf("%q was refused: %v", metric, err)
		}
	}
	for _, metric := range []string{
		"foo", "fs_", "link_", "link_speed_", "net_util_", "FS_root", "fs_Root", "fs-root", "swap_used",
		"fs_" + strings.Repeat("a", domain.ReadingNameMaxLength-2),
	} {
		if err := validateAlertRule(rule(metric, 0)); err == nil {
			t.Errorf("%q was accepted", metric)
		}
	}

	// A share stops at 100 and a link state at 1, whether the name is fixed or
	// one instance of a family. A count or a bound in milliseconds does not.
	for metric, threshold := range map[string]float64{"swap": 101, "fs_root": 101, "disk_util_sda": 100.5, "link_eth0": 2, "ntp_synced": 1.5, "net_util_eth0": 101} {
		if err := validateAlertRule(rule(metric, threshold)); err == nil {
			t.Errorf("%s > %v was accepted", metric, threshold)
		}
	}
	for metric, threshold := range map[string]float64{"fs_root": 100, "link_down": 3, "nic_errors_eno1": 500, "ntp_maxerror_ms": 1000, "net_util_eth0": 80, "link_speed_eth0": 125_000_000} {
		if err := validateAlertRule(rule(metric, threshold)); err != nil {
			t.Errorf("%s > %v was refused: %v", metric, threshold, err)
		}
	}
}

// The preventive-inspection case end to end: a mount filling past 80% fires
// through the real ingest path, clears when it drains, and the form is told
// which per-mount names the node reports.
func TestARuleOnOneMountFiresAndResolves(t *testing.T) {
	memory := store.NewMemory()
	memory.UpsertResource(domain.Resource{ID: "node-01", Name: "node-01", Type: domain.ResourceNode, Health: domain.HealthHealthy, AgentID: "agent-node-01"})
	handler := New(memory, "test-token", "").Handler()
	send := func(method, path, body string, agent bool) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		if agent {
			agentAuthorize(request)
		} else {
			authorize(request)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	alertStatus := func() string {
		var body struct{ Items []domain.Alert }
		if err := json.Unmarshal(send(http.MethodGet, "/api/v1/alerts", "", false).Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Items) != 1 {
			return ""
		}
		return body.Items[0].Status
	}

	if got := send(http.MethodPost, "/api/v1/alert-rules", `{"name":"x","metric":"foo","operator":">","threshold":1,"duration":"0s","severity":"warning","enabled":true}`, false); got.Code != http.StatusBadRequest {
		t.Fatalf("rule on foo = %d", got.Code)
	}
	if got := send(http.MethodPost, "/api/v1/alert-rules", `{"name":"Root full","metric":"fs_root","operator":">=","threshold":80,"duration":"0s","severity":"critical","enabled":true}`, false); got.Code != http.StatusCreated {
		t.Fatalf("rule on fs_root = %d %s", got.Code, got.Body.String())
	}

	send(http.MethodPost, "/api/v1/agents/agent-node-01/metrics", `{"resourceId":"node-01","cpu":5,"values":{"fs_root":85,"fs_var_lib_mysql":40,"swap":3}}`, true)
	if status := alertStatus(); status != "firing" {
		t.Fatalf("at 85%% the alert is %q", status)
	}
	send(http.MethodPost, "/api/v1/agents/agent-node-01/metrics", `{"resourceId":"node-01","cpu":5,"values":{"fs_root":70,"fs_var_lib_mysql":40,"swap":3}}`, true)
	if status := alertStatus(); status != "resolved" {
		t.Fatalf("at 70%% the alert is %q", status)
	}

	var rules struct {
		Metrics         []domain.MetricReading
		ReportedMetrics []string
	}
	if err := json.Unmarshal(send(http.MethodGet, "/api/v1/alert-rules", "", false).Body.Bytes(), &rules); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rules.ReportedMetrics, []string{"fs_root", "fs_var_lib_mysql"}) {
		t.Errorf("reported per-mount names = %v", rules.ReportedMetrics)
	}
	if !slices.ContainsFunc(rules.Metrics, func(m domain.MetricReading) bool { return m.Name == "fs_" && m.Family && m.Unit == domain.UnitPercent }) {
		t.Errorf("the catalog sent to the form lacks the fs_ family: %+v", rules.Metrics)
	}
}

// docs/api.md lists what a rule may name; a catalog entry it leaves out is a
// reading operators cannot find.
func TestTheAPIDocListsEveryCatalogReading(t *testing.T) {
	doc, err := os.ReadFile("../../../../docs/api.md")
	// The image build runs these tests without docs/ in its context. CI's own
	// test job has the whole checkout, so there a missing file still fails.
	if errors.Is(err, fs.ErrNotExist) && os.Getenv("CI") == "" {
		t.Skip("docs/api.md is not in this build context")
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, reading := range domain.MetricCatalog {
		listed := "`" + reading.Name + "`"
		if reading.Family {
			listed = "`" + reading.Name + "<"
		}
		if !strings.Contains(string(doc), listed) {
			t.Errorf("docs/api.md does not list %s", listed)
		}
	}
}
