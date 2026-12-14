package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

const slackHook = "https://hooks.slack.com/services/T000/B000/secretpart"

// configure gives a fixture one of everything an alert config file carries.
func (f *exportFixture) configure() {
	f.t.Helper()
	post := func(path, body string) map[string]any {
		got := f.call(http.MethodPost, path, body)
		if got.Code != http.StatusCreated {
			f.t.Fatalf("%s = %d %s", path, got.Code, got.Body.String())
		}
		var created map[string]any
		_ = json.Unmarshal(got.Body.Bytes(), &created)
		return created
	}
	channel := post("/api/v1/notification-channels", `{"name":"ops","type":"webhook","url":"`+slackHook+`","headers":{"X-Token":"hunter2"},"bodyTemplate":"{\"text\": \"{{message}}\"}","enabled":true}`)
	post("/api/v1/notification-routes", `{"name":"critical to ops","channelIds":["`+channel["id"].(string)+`"],"severities":["critical"],"enabled":true}`)
	post("/api/v1/alert-rules", `{"name":"CPU high","metric":"cpu","operator":">","threshold":90,"duration":"5m","severity":"critical","enabled":true}`)
	post("/api/v1/alert-inhibitions", `{"name":"critical hides warning","sourceSeverity":"critical","targetSeverity":"warning","enabled":true}`)
	start := time.Now().UTC().Add(time.Hour)
	post("/api/v1/alert-silences", `{"name":"patch night","startsAt":"`+start.Format(time.RFC3339)+`","endsAt":"`+start.Add(2*time.Hour).Format(time.RFC3339)+`"}`)
}

func (f *exportFixture) export(query string) (alertConfig, string) {
	f.t.Helper()
	got := f.call(http.MethodGet, "/api/v1/alert-config/export"+query, "")
	if got.Code != http.StatusOK {
		f.t.Fatalf("export = %d %s", got.Code, got.Body.String())
	}
	var config alertConfig
	if err := json.Unmarshal(got.Body.Bytes(), &config); err != nil {
		f.t.Fatal(err)
	}
	return config, got.Body.String()
}

// shape is what a person would compare between two installs: every item by
// id and the fields that make it behave, without timestamps.
func shape(config alertConfig) string {
	for index := range config.Rules {
		config.Rules[index].CreatedAt, config.Rules[index].UpdatedAt = time.Time{}, time.Time{}
	}
	for index := range config.Silences {
		config.Silences[index].CreatedAt = time.Time{}
	}
	for index := range config.Inhibitions {
		config.Inhibitions[index].CreatedAt, config.Inhibitions[index].UpdatedAt = time.Time{}, time.Time{}
	}
	for index := range config.Channels {
		config.Channels[index].CreatedAt, config.Channels[index].UpdatedAt = time.Time{}, time.Time{}
	}
	for index := range config.Routes {
		config.Routes[index].CreatedAt, config.Routes[index].UpdatedAt = time.Time{}, time.Time{}
	}
	data, _ := json.Marshal([]any{config.Rules, config.Silences, config.Inhibitions, config.Channels, config.Routes})
	return string(data)
}

func TestAlertConfigRoundTripsIntoAFreshInstall(t *testing.T) {
	source := newExportFixture(t)
	source.configure()
	file, raw := source.export("?secrets=include")
	if !strings.Contains(raw, "secretpart") || !strings.Contains(raw, "hunter2") {
		t.Fatal("an export with secrets included lost them")
	}

	target := newExportFixture(t)
	imported := target.call(http.MethodPost, "/api/v1/alert-config/import", raw)
	if imported.Code != http.StatusOK {
		t.Fatalf("import = %d %s", imported.Code, imported.Body.String())
	}
	var result struct{ Created, Updated, Skipped int }
	_ = json.Unmarshal(imported.Body.Bytes(), &result)
	if result.Created != 5 || result.Updated != 0 {
		t.Fatalf("import = %s", imported.Body.String())
	}
	restored, _ := target.export("?secrets=include")
	if shape(restored) != shape(file) {
		t.Fatalf("restored config differs\nwant %s\n got %s", shape(file), shape(restored))
	}

	// The same file again changes nothing: a merge by id.
	again := target.call(http.MethodPost, "/api/v1/alert-config/import", raw)
	_ = json.Unmarshal(again.Body.Bytes(), &result)
	if again.Code != http.StatusOK || result.Created != 0 || result.Updated != 5 {
		t.Fatalf("second import = %d %s", again.Code, again.Body.String())
	}
	if twice, _ := target.export("?secrets=include"); shape(twice) != shape(file) {
		t.Fatal("importing twice changed the config")
	}
}

func TestAlertConfigExportMasksChannelSecretsByDefault(t *testing.T) {
	f := newExportFixture(t)
	f.configure()
	file, raw := f.export("")
	if strings.Contains(raw, "secretpart") || strings.Contains(raw, "hunter2") {
		t.Fatalf("a default export carries a channel secret: %s", raw)
	}
	if file.Secrets != "masked" || file.Channels[0].URL != "https://hooks.slack.com/***" || file.Channels[0].Headers["X-Token"] != "***" {
		t.Fatalf("channel = %+v", file.Channels[0])
	}

	bindViewer(f.server)
	if got := f.as("test-viewer", http.MethodGet, "/api/v1/alert-config/export?secrets=include", ""); got.Code != http.StatusForbidden {
		t.Fatalf("a viewer asking for secrets = %d, want 403", got.Code)
	}

	// Into the same install, a masked file keeps the secrets it has.
	if got := f.call(http.MethodPost, "/api/v1/alert-config/import", raw); got.Code != http.StatusOK {
		t.Fatalf("masked re-import = %d %s", got.Code, got.Body.String())
	}
	if kept, _ := f.export("?secrets=include"); kept.Channels[0].URL != slackHook || kept.Channels[0].Headers["X-Token"] != "hunter2" {
		t.Fatalf("a masked import overwrote the secret: %+v", kept.Channels[0])
	}
}

func TestAlertConfigImportChecksEverythingBeforeWritingAnything(t *testing.T) {
	source := newExportFixture(t)
	source.configure()
	_, masked := source.export("")
	file, _ := source.export("?secrets=include")
	file.Rules = append(file.Rules, domain.AlertRule{ID: "alert-rule-bad", Name: "bad", Metric: "no_such_metric", Operator: ">", Duration: "1m", Severity: "critical", Enabled: true})
	broken, _ := json.Marshal(file)

	target := newExportFixture(t)
	for name, body := range map[string]string{"masked secrets into a fresh install": masked, "one invalid rule": string(broken)} {
		got := target.call(http.MethodPost, "/api/v1/alert-config/import", body)
		if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "problems") {
			t.Errorf("%s = %d %s", name, got.Code, got.Body.String())
		}
	}
	_, valid := source.export("?secrets=include")
	dry := target.call(http.MethodPost, "/api/v1/alert-config/import?dryRun=true", valid)
	var plan struct {
		DryRun  bool
		Created int
	}
	_ = json.Unmarshal(dry.Body.Bytes(), &plan)
	if dry.Code != http.StatusOK || !plan.DryRun || plan.Created != 5 {
		t.Fatalf("dry run = %d %s", dry.Code, dry.Body.String())
	}
	empty, _ := target.export("")
	if n := len(empty.Rules) + len(empty.Channels) + len(empty.Routes) + len(empty.Silences) + len(empty.Inhibitions); n != 0 {
		t.Fatalf("a refused or dry-run import wrote %d items", n)
	}
}

func TestAlertConfigImportSkipsSilencesThatHaveEnded(t *testing.T) {
	f := newExportFixture(t)
	ended := time.Now().UTC().Add(-48 * time.Hour)
	file := alertConfig{Kind: alertConfigKind, Version: alertConfigVersion, Silences: []domain.AlertSilence{{ID: "alert-silence-1", Name: "last week", StartsAt: ended, EndsAt: ended.Add(time.Hour), ResourceIDs: []string{"node-gone"}}}}
	body, _ := json.Marshal(file)
	got := f.call(http.MethodPost, "/api/v1/alert-config/import", string(body))
	var result struct{ Skipped int }
	_ = json.Unmarshal(got.Body.Bytes(), &result)
	if got.Code != http.StatusOK || result.Skipped != 1 || len(f.memory.ListAlertSilences()) != 0 {
		t.Fatalf("import = %d %s", got.Code, got.Body.String())
	}
}
