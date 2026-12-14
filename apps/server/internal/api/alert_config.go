package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// alertConfig is everything that decides when an alert fires and where it is
// sent, in one file. KloudView is not in the site's backups, so this file is
// how alerting comes back after a reinstall.
type alertConfig struct {
	Kind        string                       `json:"kind"`
	Version     int                          `json:"version"`
	ExportedAt  time.Time                    `json:"exportedAt"`
	Secrets     string                       `json:"secrets"`
	Rules       []domain.AlertRule           `json:"rules"`
	Silences    []domain.AlertSilence        `json:"silences"`
	Inhibitions []domain.AlertInhibition     `json:"inhibitions"`
	Channels    []domain.NotificationChannel `json:"channels"`
	Routes      []domain.NotificationRoute   `json:"routes"`
}

const (
	alertConfigKind    = "kloudview-alert-config"
	alertConfigVersion = 1
	// maskedSecret stands in for a webhook URL's path and query, each header
	// value and the body template. A channel's URL path is usually its
	// credential, and a receiver may want its token in the body.
	maskedSecret = "***"
	// alertSecretsAction is carried by an action wildcard, which of the
	// built-in roles only role-admin holds, like reading raw logs. Channel
	// credentials leave in clear only for an administrator.
	alertSecretsAction = "read-secrets"
)

func maskChannel(channel domain.NotificationChannel) domain.NotificationChannel {
	if parsed, err := url.Parse(channel.URL); err == nil && parsed.Host != "" {
		channel.URL = parsed.Scheme + "://" + parsed.Host + "/" + maskedSecret
	} else {
		channel.URL = maskedSecret
	}
	if len(channel.Headers) > 0 {
		masked := map[string]string{}
		for key := range channel.Headers {
			masked[key] = maskedSecret
		}
		channel.Headers = masked
	}
	if channel.BodyTemplate != "" {
		channel.BodyTemplate = maskedSecret
	}
	return channel
}

// unmaskChannel puts back each value maskChannel hid, from the stored
// channel, so a masked file or a console edit keeps the secret it never saw.
// A masked value with no stored value behind it is an error. A masked header
// or body template is kept only while the channel still sends to exactly the
// stored URL: otherwise someone who may edit channels but not read their
// secrets could point the URL at their own server and have the stored
// Authorization header or token-bearing body sent there.
func unmaskChannel(item, previous domain.NotificationChannel, existed bool) (domain.NotificationChannel, error) {
	masked := maskChannel(previous)
	sameURL := existed && item.URL == previous.URL
	if item.URL == maskedSecret || strings.HasSuffix(item.URL, "/"+maskedSecret) {
		if !existed || item.URL != masked.URL {
			return item, errors.New("its URL is masked and no stored channel has that host; write the whole URL")
		}
		item.URL = previous.URL
		sameURL = true
	}
	keepsSecret := item.BodyTemplate == maskedSecret
	for _, value := range item.Headers {
		keepsSecret = keepsSecret || value == maskedSecret
	}
	if keepsSecret && !sameURL {
		return item, errors.New("its URL changed, so masked headers and body template are not carried over; write them again")
	}
	if len(item.Headers) > 0 {
		headers := map[string]string{}
		for key, value := range item.Headers {
			if value == maskedSecret {
				stored, known := previous.Headers[key]
				if !existed || !known {
					return item, fmt.Errorf("header %s is masked and has no current value to keep", key)
				}
				value = stored
			}
			headers[key] = value
		}
		item.Headers = headers
	}
	if item.BodyTemplate == maskedSecret {
		if !existed || previous.BodyTemplate == "" {
			return item, errors.New("its body template is masked and has no current value to keep")
		}
		item.BodyTemplate = previous.BodyTemplate
	}
	return item, nil
}

// importID is what an id in a file may hold: ':' would collide in alertKey,
// and '/' could not be addressed by an item's PUT or DELETE.
var importID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// sameConfig reports whether an imported item would store what is stored,
// timestamps aside.
func sameConfig(next, stored any) bool {
	fields := func(item any) map[string]any {
		data, _ := json.Marshal(item)
		out := map[string]any{}
		_ = json.Unmarshal(data, &out)
		delete(out, "createdAt")
		delete(out, "updatedAt")
		return out
	}
	return reflect.DeepEqual(fields(next), fields(stored))
}

func (s *Server) canRead(r *http.Request, path string, tags map[string]string) bool {
	return s.access.Evaluate(access.Request{SubjectID: s.subjectFromRequest(r), Resource: "alert-rules", Action: "read", ResourcePath: path, Tags: tags}).Allowed
}

// exportAlertConfig writes the caller's alerting setup. Channel secrets are
// masked unless secrets=include is asked for by someone allowed to read them.
func (s *Server) exportAlertConfig(w http.ResponseWriter, r *http.Request) {
	config := alertConfig{Kind: alertConfigKind, Version: alertConfigVersion, ExportedAt: time.Now().UTC(), Secrets: "masked",
		Rules: []domain.AlertRule{}, Silences: []domain.AlertSilence{}, Inhibitions: []domain.AlertInhibition{}, Channels: []domain.NotificationChannel{}, Routes: []domain.NotificationRoute{}}
	switch r.URL.Query().Get("secrets") {
	case "", "masked":
	case "include":
		if !s.access.Evaluate(access.Request{SubjectID: s.subjectFromRequest(r), Resource: "alert-rules", Action: alertSecretsAction}).Allowed {
			writeError(w, http.StatusForbidden, "access_denied", "reading channel secrets needs alert-rules "+alertSecretsAction)
			return
		}
		config.Secrets = "included"
	default:
		writeError(w, http.StatusBadRequest, "invalid_export", "secrets must be masked or include")
		return
	}
	for _, item := range s.store.ListAlertRules() {
		if s.canRead(r, item.ScopePath, item.Selector) {
			config.Rules = append(config.Rules, item)
		}
	}
	for _, item := range s.store.ListAlertSilences() {
		if s.canRead(r, item.ScopePath, item.Selector) {
			config.Silences = append(config.Silences, item)
		}
	}
	for _, item := range s.store.ListAlertInhibitions() {
		if s.canRead(r, item.ScopePath, item.Selector) {
			config.Inhibitions = append(config.Inhibitions, item)
		}
	}
	for _, item := range s.store.ListNotificationChannels() {
		if config.Secrets == "masked" {
			item = maskChannel(item)
		}
		config.Channels = append(config.Channels, item)
	}
	for _, item := range s.store.ListNotificationRoutes() {
		if s.canRead(r, item.ScopePath, item.Selector) {
			config.Routes = append(config.Routes, item)
		}
	}
	w.Header().Set("Content-Disposition", `attachment; filename="kloudview-alert-config-`+config.ExportedAt.Format("20060102")+`.json"`)
	writeJSON(w, http.StatusOK, config)
}

// alertConfigWrite runs a write to the alert configuration alone among
// them. An import holds it from its check to its last write, so no other
// write lands between the two.
func (s *Server) alertConfigWrite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.alertConfigMu.Lock()
		defer s.alertConfigMu.Unlock()
		next.ServeHTTP(w, r)
	})
}

// importStep is one item of an import: what it is, what the import does to
// it, the stored item it was decided against, and the write that does it.
// Every step is checked before any runs.
type importStep struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Action string `json:"action"`
	Reason string `json:"reason,omitempty"`
	stored any
	apply  func()
}

// planDigest names a plan and the stored items it was made against. A dry
// run returns it; an apply that sends it back is refused when the plan made
// now differs, as it does when an item was edited, created or deleted since
// the check. A channel enters masked: the digest is handed to callers who may
// not read its secrets, and its updatedAt still moves when only they change.
func planDigest(steps []importStep) string {
	hash := sha256.New()
	for _, step := range steps {
		stored, _ := json.Marshal(step.stored)
		fmt.Fprintf(hash, "%s\x00%s\x00%s\x00%s\x00%s\n", step.Kind, step.ID, step.Action, step.Reason, stored)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// importAlertConfig merges a file into the running setup by ID: an item whose
// ID exists is replaced, a new ID is created, an item equal to what is stored
// is left alone, and nothing absent from the file is touched. Importing the
// same file twice writes nothing the second time, so no rule is reset and no
// alert re-fires.
// Merge rather than replace, so a partial or older file can never delete
// alerting that is working. With dryRun=true it reports the plan only; an
// apply must send that plan back, so nothing is written that was not seen.
func (s *Server) importAlertConfig(w http.ResponseWriter, r *http.Request) {
	dryRun := r.URL.Query().Get("dryRun") == "true"
	checked := r.URL.Query().Get("plan")
	if !dryRun && checked == "" {
		writeError(w, http.StatusBadRequest, "plan_required", "an import needs the plan of a check: send the file with dryRun=true first, then send it again with plan=<the plan it returned>; nothing was imported")
		return
	}
	var config alertConfig
	if err := readJSONLimit(r, &config, 8<<20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	// The route holds alertConfigMu, so the plan is made against the state
	// its writes land on.
	steps, problems := s.planAlertImport(r, config, time.Now().UTC())
	if len(problems) > 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":    map[string]string{"code": "invalid_import", "message": fmt.Sprintf("%d problems; nothing was imported", len(problems))},
			"problems": problems,
		})
		return
	}
	digest := planDigest(steps)
	if !dryRun && checked != digest {
		writeError(w, http.StatusConflict, "import_changed", "the alert config changed after the file was checked; nothing was imported, check the file again")
		return
	}
	if !dryRun {
		for _, step := range steps {
			if step.apply != nil {
				step.apply()
			}
		}
		s.recomputeInhibitions()
		s.invalidateOverview()
	}
	counts := map[string]int{"create": 0, "update": 0, "unchanged": 0, "skip": 0}
	for _, step := range steps {
		counts[step.Action]++
	}
	writeJSON(w, http.StatusOK, map[string]any{"dryRun": dryRun, "plan": digest, "created": counts["create"], "updated": counts["update"], "unchanged": counts["unchanged"], "skipped": counts["skip"], "items": steps})
}

func (s *Server) planAlertImport(r *http.Request, config alertConfig, now time.Time) ([]importStep, []string) {
	problems := []string{}
	if config.Kind != alertConfigKind || config.Version != alertConfigVersion {
		return nil, []string{fmt.Sprintf("not a %s version %d file", alertConfigKind, alertConfigVersion)}
	}
	steps := []importStep{}
	seen := map[string]bool{}
	// step checks what every item shares: an ID, unique in its kind, and the
	// caller's grant on the scope it had and the scope it will have.
	step := func(kind, id, name string, existed bool, previous, next func() (string, map[string]string)) (importStep, bool) {
		item := importStep{Kind: kind, ID: id, Name: name, Action: "create"}
		if !importID.MatchString(id) {
			problems = append(problems, fmt.Sprintf("%s %q: an id of 1 to 128 letters, digits, '.', '_' or '-' is required", kind, name))
			return item, false
		}
		if seen[kind+"/"+id] {
			problems = append(problems, fmt.Sprintf("%s %s: appears twice", kind, id))
			return item, false
		}
		seen[kind+"/"+id] = true
		action := "create"
		if existed {
			item.Action, action = "update", "update"
			path, tags := previous()
			if !s.authorizeConfiguredScope(r, "alert-rules", action, path, tags) {
				problems = append(problems, fmt.Sprintf("%s %s: the existing item's scope is not assigned to you", kind, id))
				return item, false
			}
		}
		path, tags := next()
		if !s.authorizeConfiguredScope(r, "alert-rules", action, path, tags) {
			problems = append(problems, fmt.Sprintf("%s %s: scope %q is not assigned to you", kind, id, path))
			return item, false
		}
		return item, true
	}
	invalid := func(kind, id string, err error) {
		problems = append(problems, fmt.Sprintf("%s %s: %v", kind, id, err))
	}
	// settle adds a checked item: unchanged when it equals what is stored,
	// otherwise with the write that applies it.
	settle := func(plan importStep, existed bool, next, stored any, apply func()) {
		if plan.stored == nil {
			plan.stored = stored
		}
		if existed && sameConfig(next, stored) {
			plan.Action = "unchanged"
		} else {
			plan.apply = apply
		}
		steps = append(steps, plan)
	}

	channels := map[string]bool{}
	for _, item := range config.Channels {
		previous, existed := s.store.NotificationChannel(item.ID)
		plan, ok := step("channel", item.ID, item.Name, existed, func() (string, map[string]string) { return "", nil }, func() (string, map[string]string) { return "", nil })
		if !ok {
			continue
		}
		item, err := unmaskChannel(item, previous, existed)
		if err != nil {
			invalid("channel", item.ID, fmt.Errorf("%w; export with secrets included, or write the value into the file", err))
			continue
		}
		if err := validateNotificationChannel(item); err != nil {
			invalid("channel", item.ID, err)
			continue
		}
		channels[item.ID] = true
		plan.stored = maskChannel(previous)
		settle(plan, existed, item, previous, func() { s.store.PutNotificationChannel(item) })
	}

	for _, item := range config.Routes {
		previous, existed := s.store.NotificationRoute(item.ID)
		plan, ok := step("route", item.ID, item.Name, existed, func() (string, map[string]string) { return previous.ScopePath, previous.Selector }, func() (string, map[string]string) { return item.ScopePath, item.Selector })
		if !ok {
			continue
		}
		known := func(id string) bool { _, stored := s.store.NotificationChannel(id); return stored || channels[id] }
		if err := validateNotificationRoute(item, known); err != nil {
			invalid("route", item.ID, err)
			continue
		}
		settle(plan, existed, item, previous, func() { s.store.PutNotificationRoute(item) })
	}

	// The rules as the import leaves them, so each is checked against the
	// fleet's limits with the ones before it already in.
	rules := s.store.ListAlertRules()
	for _, item := range config.Rules {
		previous, existed := s.store.AlertRule(item.ID)
		plan, ok := step("rule", item.ID, item.Name, existed, func() (string, map[string]string) { return previous.ScopePath, previous.Selector }, func() (string, map[string]string) { return item.ScopePath, item.Selector })
		if !ok {
			continue
		}
		if err := validateAlertRule(item); err != nil {
			invalid("rule", item.ID, err)
			continue
		}
		rules = withRule(rules, item)
		if err := s.checkCollectionLimits(rules, item); err != nil {
			invalid("rule", item.ID, err)
			continue
		}
		settle(plan, existed, item, previous, func() {
			// As an edit does: alerts the old condition raised are closed.
			var before *domain.AlertRule
			if existed {
				s.deactivateAlertRule(item.ID)
				before = &previous
			}
			stored := s.store.PutAlertRule(item)
			s.recordRuleChange(r, before, &stored, "import")
		})
	}

	for _, item := range config.Inhibitions {
		previous, existed := s.store.AlertInhibition(item.ID)
		plan, ok := step("inhibition", item.ID, item.Name, existed, func() (string, map[string]string) { return previous.ScopePath, previous.Selector }, func() (string, map[string]string) { return item.ScopePath, item.Selector })
		if !ok {
			continue
		}
		if err := validateInhibition(item); err != nil {
			invalid("inhibition", item.ID, err)
			continue
		}
		settle(plan, existed, item, previous, func() { s.store.PutAlertInhibition(item) })
	}

	for _, item := range config.Silences {
		previous, existed := s.store.AlertSilence(item.ID)
		plan, ok := step("silence", item.ID, item.Name, existed, func() (string, map[string]string) { return previous.ScopePath, previous.Selector }, func() (string, map[string]string) { return item.ScopePath, item.Selector })
		if !ok {
			continue
		}
		// A window that has closed silences nothing; after a reinstall its
		// hosts may not even be known yet.
		if !item.EndsAt.After(now) {
			plan.Action, plan.Reason, plan.stored = "skip", "ended", previous
			steps = append(steps, plan)
			continue
		}
		if err := validateAlertSilence(item); err != nil {
			invalid("silence", item.ID, err)
			continue
		}
		action := map[bool]string{true: "update", false: "create"}[existed]
		resourcesOK := true
		for _, id := range item.ResourceIDs {
			if _, known := s.store.Resource(id); !known {
				problems = append(problems, fmt.Sprintf("silence %s: unknown resource %s", item.ID, id))
				resourcesOK = false
			} else if !s.authorizeResourceTarget(r, "alert-rules", action, id) {
				problems = append(problems, fmt.Sprintf("silence %s: resource %s is not assigned to you", item.ID, id))
				resourcesOK = false
			}
		}
		if !resourcesOK {
			continue
		}
		// Who set a silence up is recorded, not imported: a file cannot name
		// someone else as its author.
		item.CreatedBy = s.subjectFromRequest(r)
		if existed {
			item.CreatedBy = previous.CreatedBy
		}
		settle(plan, existed, item, previous, func() { s.applyAlertSilence(s.store.PutAlertSilence(item)) })
	}
	return steps, problems
}
