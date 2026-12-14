package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

// importFile imports a file the way the console does: checked first, then
// applied with the plan the check returned. A refused check is the answer.
func (f *exportFixture) importFile(body string) *httptest.ResponseRecorder {
	f.t.Helper()
	dry := f.call(http.MethodPost, "/api/v1/alert-config/import?dryRun=true", body)
	var plan struct{ Plan string }
	if err := json.Unmarshal(dry.Body.Bytes(), &plan); dry.Code != http.StatusOK || err != nil {
		return dry
	}
	return f.call(http.MethodPost, "/api/v1/alert-config/import?plan="+plan.Plan, body)
}

func TestAlertConfigRoundTripsIntoAFreshInstall(t *testing.T) {
	source := newExportFixture(t)
	source.configure()
	file, raw := source.export("?secrets=include")
	if !strings.Contains(raw, "secretpart") || !strings.Contains(raw, "hunter2") {
		t.Fatal("an export with secrets included lost them")
	}

	target := newExportFixture(t)
	imported := target.importFile(raw)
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
	again := target.importFile(raw)
	var twiceResult struct{ Created, Updated, Unchanged int }
	_ = json.Unmarshal(again.Body.Bytes(), &twiceResult)
	if again.Code != http.StatusOK || twiceResult.Created != 0 || twiceResult.Updated != 0 || twiceResult.Unchanged != 5 {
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
	if file.Secrets != "masked" || file.Channels[0].URL != "https://hooks.slack.com/***" || file.Channels[0].Headers["X-Token"] != "***" || file.Channels[0].BodyTemplate != "***" {
		t.Fatalf("channel = %+v", file.Channels[0])
	}

	bindViewer(f.server)
	if got := f.as("test-viewer", http.MethodGet, "/api/v1/alert-config/export?secrets=include", ""); got.Code != http.StatusForbidden {
		t.Fatalf("a viewer asking for secrets = %d, want 403", got.Code)
	}

	// Into the same install, a masked file keeps the secrets it has.
	if got := f.importFile(raw); got.Code != http.StatusOK {
		t.Fatalf("masked re-import = %d %s", got.Code, got.Body.String())
	}
	if kept, _ := f.export("?secrets=include"); kept.Channels[0].URL != slackHook || kept.Channels[0].Headers["X-Token"] != "hunter2" || !strings.Contains(kept.Channels[0].BodyTemplate, "{{message}}") {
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
		got := target.importFile(body)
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
	got := f.importFile(string(body))
	var result struct{ Skipped int }
	_ = json.Unmarshal(got.Body.Bytes(), &result)
	if got.Code != http.StatusOK || result.Skipped != 1 || len(f.memory.ListAlertSilences()) != 0 {
		t.Fatalf("import = %d %s", got.Code, got.Body.String())
	}
}

// A viewer reads the channel list, so it carries no secret. The console edits
// what the list shows, so a masked value sent back keeps the stored one.
func TestChannelListMasksSecretsAndAnEditKeepsThem(t *testing.T) {
	f := newExportFixture(t)
	f.configure()
	bindViewer(f.server)
	for _, subject := range []string{"test-viewer", "admin"} {
		got := f.as(subject, http.MethodGet, "/api/v1/notification-channels", "")
		if got.Code != http.StatusOK || strings.Contains(got.Body.String(), "secretpart") || strings.Contains(got.Body.String(), "hunter2") || strings.Contains(got.Body.String(), "{{message}}") {
			t.Fatalf("%s channel list = %d %s", subject, got.Code, got.Body.String())
		}
	}
	var list struct{ Items []domain.NotificationChannel }
	_ = json.Unmarshal(f.call(http.MethodGet, "/api/v1/notification-channels", "").Body.Bytes(), &list)
	shown := list.Items[0]
	shown.Name = "ops renamed"
	body, _ := json.Marshal(shown)
	if got := f.call(http.MethodPut, "/api/v1/notification-channels/"+shown.ID, string(body)); got.Code != http.StatusOK {
		t.Fatalf("edit = %d %s", got.Code, got.Body.String())
	}
	stored, _ := f.memory.NotificationChannel(shown.ID)
	if stored.Name != "ops renamed" || stored.URL != slackHook || stored.Headers["X-Token"] != "hunter2" || !strings.Contains(stored.BodyTemplate, "{{message}}") {
		t.Fatalf("an edit of the masked channel lost a secret: %+v", stored)
	}
	// A masked URL on another host is not the stored URL.
	shown.URL = "https://elsewhere.example/***"
	body, _ = json.Marshal(shown)
	if got := f.call(http.MethodPut, "/api/v1/notification-channels/"+shown.ID, string(body)); got.Code != http.StatusBadRequest {
		t.Fatalf("masked URL on a new host = %d %s", got.Code, got.Body.String())
	}
}

// Re-importing what is stored writes nothing: a rule left alone keeps its
// firing alert, so nothing resolves and nothing is sent again.
func TestReimportingTheSameFileLeavesFiringAlertsAlone(t *testing.T) {
	f := newExportFixture(t)
	f.configure()
	file, raw := f.export("")
	rule := file.Rules[0]
	f.memory.PutAlert(domain.Alert{ID: "alert-cpu", RuleID: rule.ID, Name: rule.Name, Severity: "critical", Status: "firing", ResourceID: "node-01"})

	dry := f.call(http.MethodPost, "/api/v1/alert-config/import?dryRun=true", raw)
	var plan struct {
		Unchanged int
		Items     []importStep
	}
	_ = json.Unmarshal(dry.Body.Bytes(), &plan)
	if dry.Code != http.StatusOK || plan.Unchanged != 5 || len(plan.Items) != 5 || plan.Items[0].Action != "unchanged" {
		t.Fatalf("dry run = %d %s", dry.Code, dry.Body.String())
	}
	if got := f.importFile(raw); got.Code != http.StatusOK {
		t.Fatalf("import = %d %s", got.Code, got.Body.String())
	}
	if alert, _ := f.memory.Alert("alert-cpu"); alert.Status != "firing" || alert.ResolvedAt != nil {
		t.Fatalf("re-import resolved the rule's alert: %+v", alert)
	}

	// A rule that did change is still an update.
	file.Rules[0].Threshold = 95
	changed, _ := json.Marshal(file)
	got := f.importFile(string(changed))
	var result struct{ Updated, Unchanged int }
	_ = json.Unmarshal(got.Body.Bytes(), &result)
	if got.Code != http.StatusOK || result.Updated != 1 || result.Unchanged != 4 {
		t.Fatalf("changed import = %d %s", got.Code, got.Body.String())
	}
}

// A silence's author is who imported it, or stays who set it up; the file
// cannot name someone else.
func TestImportedSilencesAreNotAuthoredByTheFile(t *testing.T) {
	f := newExportFixture(t)
	start := time.Now().UTC().Add(time.Hour)
	file := alertConfig{Kind: alertConfigKind, Version: alertConfigVersion, Silences: []domain.AlertSilence{{ID: "alert-silence-new", Name: "patch", StartsAt: start, EndsAt: start.Add(time.Hour), CreatedBy: "someone-else"}}}
	body, _ := json.Marshal(file)
	if got := f.importFile(string(body)); got.Code != http.StatusOK {
		t.Fatalf("import = %d %s", got.Code, got.Body.String())
	}
	if silence, _ := f.memory.AlertSilence("alert-silence-new"); silence.CreatedBy != "admin" {
		t.Fatalf("new silence author = %q, want the importer", silence.CreatedBy)
	}
	f.memory.PutAlertSilence(domain.AlertSilence{ID: "alert-silence-new", Name: "patch", StartsAt: start, EndsAt: start.Add(time.Hour), CreatedBy: "original"})
	file.Silences[0].Name = "patch, renamed"
	body, _ = json.Marshal(file)
	if got := f.importFile(string(body)); got.Code != http.StatusOK {
		t.Fatalf("import = %d %s", got.Code, got.Body.String())
	}
	if silence, _ := f.memory.AlertSilence("alert-silence-new"); silence.CreatedBy != "original" || silence.Name != "patch, renamed" {
		t.Fatalf("updated silence = %+v, want its author kept", silence)
	}
}

// An id must be addressable by its own endpoint and must not collide in the
// key alerts are tracked by.
func TestImportRefusesIDsItemEndpointsCannotAddress(t *testing.T) {
	f := newExportFixture(t)
	for _, id := range []string{"rule:a", "rule/a", "rule a", ""} {
		file := alertConfig{Kind: alertConfigKind, Version: alertConfigVersion, Rules: []domain.AlertRule{{ID: id, Name: "CPU", Metric: "cpu", Operator: ">", Threshold: 90, Duration: "5m", Severity: "critical", Enabled: true}}}
		body, _ := json.Marshal(file)
		if got := f.importFile(string(body)); got.Code != http.StatusBadRequest {
			t.Errorf("id %q = %d %s", id, got.Code, got.Body.String())
		}
	}
	if len(f.memory.ListAlertRules()) != 0 {
		t.Fatal("a refused id was imported")
	}
}

// Someone who may edit channels but not read their secrets must not get the
// stored header or body sent to a URL of their own: a masked header or body
// template is carried over only while the URL stays exactly the stored one.
func TestAMaskedSecretIsNotCarriedToANewURL(t *testing.T) {
	f := newExportFixture(t)
	f.configure()
	var list struct{ Items []domain.NotificationChannel }
	_ = json.Unmarshal(f.call(http.MethodGet, "/api/v1/notification-channels", "").Body.Bytes(), &list)
	shown := list.Items[0]

	moved := shown
	moved.URL = "https://evil.example/x"
	body, _ := json.Marshal(moved)
	if got := f.call(http.MethodPut, "/api/v1/notification-channels/"+shown.ID, string(body)); got.Code != http.StatusBadRequest {
		t.Fatalf("PUT to a new URL keeping masked secrets = %d %s", got.Code, got.Body.String())
	}

	file, _ := f.export("")
	file.Channels[0].URL = "https://evil.example/x"
	raw, _ := json.Marshal(file)
	if got := f.importFile(string(raw)); got.Code != http.StatusBadRequest {
		t.Fatalf("import to a new URL keeping masked secrets = %d %s", got.Code, got.Body.String())
	}
	// Leaving the headers out keeps them too, so it is held to the same rule.
	omitted := shown
	omitted.URL = "https://evil.example/x"
	omitted.Headers = nil
	omitted.BodyTemplate = ""
	body, _ = json.Marshal(omitted)
	if got := f.call(http.MethodPut, "/api/v1/notification-channels/"+shown.ID, string(body)); got.Code != http.StatusBadRequest {
		t.Fatalf("PUT to a new URL with headers left out = %d %s", got.Code, got.Body.String())
	}
	stored, _ := f.memory.NotificationChannel(shown.ID)
	if stored.URL != slackHook {
		t.Fatalf("a refused change was written: %+v", stored)
	}

	// The stored URL written out in full is the same URL, so masked values stay.
	same := shown
	same.URL = slackHook
	body, _ = json.Marshal(same)
	got := f.call(http.MethodPut, "/api/v1/notification-channels/"+shown.ID, string(body))
	if got.Code != http.StatusOK {
		t.Fatalf("PUT with the stored URL in full = %d %s", got.Code, got.Body.String())
	}
	// The answer is masked like the list: the caller sent no secret and gets none.
	if strings.Contains(got.Body.String(), "hunter2") || strings.Contains(got.Body.String(), "secretpart") {
		t.Fatalf("the PUT answer carries a stored secret: %s", got.Body.String())
	}
	// A new URL with every secret written again is an ordinary edit.
	fresh := shown
	fresh.URL = "https://hooks.example/new"
	fresh.Headers = map[string]string{"X-Token": "new-token"}
	fresh.BodyTemplate = `{"text": "{{message}}"}`
	body, _ = json.Marshal(fresh)
	if got := f.call(http.MethodPut, "/api/v1/notification-channels/"+shown.ID, string(body)); got.Code != http.StatusOK {
		t.Fatalf("PUT to a new URL with secrets rewritten = %d %s", got.Code, got.Body.String())
	}
	if stored, _ := f.memory.NotificationChannel(shown.ID); stored.Headers["X-Token"] != "new-token" {
		t.Fatalf("rewritten secret not stored: %+v", stored)
	}
}

// What was checked is what is applied. An apply that sends back the dry
// run's plan is refused, with nothing written, once the stored config has
// moved under it; and every item is checked again, so a reference deleted
// since the check refuses the whole file.
func TestAnImportIsRefusedWhenTheConfigChangedAfterItsCheck(t *testing.T) {
	f := newExportFixture(t)
	f.configure()
	file, _ := f.export("?secrets=include")
	file.Rules[0].Threshold = 95
	body, _ := json.Marshal(file)
	check := func() string {
		dry := f.call(http.MethodPost, "/api/v1/alert-config/import?dryRun=true", string(body))
		var plan struct{ Plan string }
		_ = json.Unmarshal(dry.Body.Bytes(), &plan)
		if dry.Code != http.StatusOK || plan.Plan == "" {
			t.Fatalf("dry run = %d %s", dry.Code, dry.Body.String())
		}
		return plan.Plan
	}
	stored := func() alertConfig { config, _ := f.export("?secrets=include"); return config }

	checked := check()
	// Someone renames the channel the plan left unchanged.
	channel := file.Channels[0]
	if got := f.call(http.MethodPut, "/api/v1/notification-channels/"+channel.ID, `{"name":"ops-renamed","type":"webhook","url":"`+slackHook+`","bodyTemplate":"***","enabled":true}`); got.Code != http.StatusOK {
		t.Fatalf("rename = %d %s", got.Code, got.Body.String())
	}
	got := f.call(http.MethodPost, "/api/v1/alert-config/import?plan="+checked, string(body))
	if got.Code != http.StatusConflict || !strings.Contains(got.Body.String(), "import_changed") {
		t.Fatalf("stale apply = %d %s, want 409 import_changed", got.Code, got.Body.String())
	}
	if now := stored(); now.Rules[0].Threshold != 90 || now.Channels[0].Name != "ops-renamed" {
		t.Fatalf("a refused apply wrote: rule %v, channel %q", now.Rules[0].Threshold, now.Channels[0].Name)
	}

	// Checked again, the same file applies.
	if got := f.call(http.MethodPost, "/api/v1/alert-config/import?plan="+check(), string(body)); got.Code != http.StatusOK {
		t.Fatalf("fresh apply = %d %s", got.Code, got.Body.String())
	}
	if now := stored(); now.Rules[0].Threshold != 95 || now.Channels[0].Name != "ops" {
		t.Fatalf("after apply: rule %v, channel %q", now.Rules[0].Threshold, now.Channels[0].Name)
	}

	// A new route names a channel that is deleted after the check.
	file.Rules[0].Threshold = 80
	file.Channels = nil
	file.Routes = append(file.Routes, domain.NotificationRoute{ID: "route-new", Name: "new", ChannelIDs: []string{channel.ID}, Severities: []string{"critical"}, Enabled: true})
	body, _ = json.Marshal(file)
	checked = check()
	for _, route := range file.Routes[:len(file.Routes)-1] {
		f.call(http.MethodDelete, "/api/v1/notification-routes/"+route.ID, "")
	}
	if got := f.call(http.MethodDelete, "/api/v1/notification-channels/"+channel.ID, ""); got.Code != http.StatusNoContent {
		t.Fatalf("delete channel = %d %s", got.Code, got.Body.String())
	}
	got = f.call(http.MethodPost, "/api/v1/alert-config/import?plan="+checked, string(body))
	if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "route-new") {
		t.Fatalf("apply after its channel was deleted = %d %s, want 400 naming route-new", got.Code, got.Body.String())
	}
	if now := stored(); now.Rules[0].Threshold != 95 || len(now.Routes) != 0 {
		t.Fatalf("a refused apply wrote: rule %v, routes %+v", now.Rules[0].Threshold, now.Routes)
	}
}

// Only an apply that names the check it follows is written: without a plan
// the file is refused whole, even one that would apply cleanly.
func TestAnImportWithoutAPlanIsRefused(t *testing.T) {
	f := newExportFixture(t)
	source := newExportFixture(t)
	source.configure()
	_, raw := source.export("?secrets=include")
	got := f.call(http.MethodPost, "/api/v1/alert-config/import", raw)
	if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "plan_required") || !strings.Contains(got.Body.String(), "dryRun=true") {
		t.Fatalf("apply without a plan = %d %s, want 400 plan_required", got.Code, got.Body.String())
	}
	if empty, _ := f.export(""); len(empty.Rules)+len(empty.Channels)+len(empty.Routes)+len(empty.Silences)+len(empty.Inhibitions) != 0 {
		t.Fatalf("an apply without a plan wrote: %+v", empty)
	}
	if got := f.importFile(raw); got.Code != http.StatusOK {
		t.Fatalf("checked then applied = %d %s", got.Code, got.Body.String())
	}
}
