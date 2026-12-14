package api

import (
	"fmt"
	"net/http"
	"net/url"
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
	// maskedSecret stands in for a webhook URL's path and query and for each
	// header value. A channel's URL path is usually its credential.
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
	return channel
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

// importStep is one item of an import: what it is, what the import does to
// it, and the write that does it. Every step is checked before any runs.
type importStep struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Action string `json:"action"`
	Reason string `json:"reason,omitempty"`
	apply  func()
}

// importAlertConfig merges a file into the running setup by ID: an item whose
// ID exists is replaced, a new ID is created, and nothing absent from the
// file is touched. Importing the same file twice changes nothing more.
// Merge rather than replace, so a partial or older file can never delete
// alerting that is working. With dryRun=true it reports the plan only.
func (s *Server) importAlertConfig(w http.ResponseWriter, r *http.Request) {
	var config alertConfig
	if err := readJSONLimit(r, &config, 8<<20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	steps, problems := s.planAlertImport(r, config, time.Now().UTC())
	if len(problems) > 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":    map[string]string{"code": "invalid_import", "message": fmt.Sprintf("%d problems; nothing was imported", len(problems))},
			"problems": problems,
		})
		return
	}
	dryRun := r.URL.Query().Get("dryRun") == "true"
	if !dryRun {
		for _, step := range steps {
			if step.apply != nil {
				step.apply()
			}
		}
		s.recomputeInhibitions()
		s.invalidateOverview()
	}
	counts := map[string]int{"create": 0, "update": 0, "skip": 0}
	for _, step := range steps {
		counts[step.Action]++
	}
	writeJSON(w, http.StatusOK, map[string]any{"dryRun": dryRun, "created": counts["create"], "updated": counts["update"], "skipped": counts["skip"], "items": steps})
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
		if strings.TrimSpace(id) == "" || len(id) > 128 {
			problems = append(problems, fmt.Sprintf("%s %q: an id of at most 128 characters is required", kind, name))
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

	channels := map[string]bool{}
	for _, item := range config.Channels {
		previous, existed := s.store.NotificationChannel(item.ID)
		plan, ok := step("channel", item.ID, item.Name, existed, func() (string, map[string]string) { return "", nil }, func() (string, map[string]string) { return "", nil })
		if !ok {
			continue
		}
		if item.URL == maskedSecret || strings.HasSuffix(item.URL, "/"+maskedSecret) {
			if !existed {
				problems = append(problems, fmt.Sprintf("channel %s: its URL is masked and no channel with this id exists; export with secrets included, or write the URL into the file", item.ID))
				continue
			}
			item.URL = previous.URL
		}
		for key, value := range item.Headers {
			if value == maskedSecret {
				if existing, known := previous.Headers[key]; existed && known {
					item.Headers[key] = existing
				} else {
					problems = append(problems, fmt.Sprintf("channel %s: header %s is masked and has no current value to keep", item.ID, key))
				}
			}
		}
		if err := validateNotificationChannel(item); err != nil {
			invalid("channel", item.ID, err)
			continue
		}
		channels[item.ID] = true
		plan.apply = func() { s.store.PutNotificationChannel(item) }
		steps = append(steps, plan)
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
		plan.apply = func() { s.store.PutNotificationRoute(item) }
		steps = append(steps, plan)
	}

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
		plan.apply = func() {
			// As an edit does: alerts the old condition raised are closed.
			if existed {
				s.deactivateAlertRule(item.ID)
			}
			s.store.PutAlertRule(item)
		}
		steps = append(steps, plan)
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
		plan.apply = func() { s.store.PutAlertInhibition(item) }
		steps = append(steps, plan)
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
			plan.Action, plan.Reason = "skip", "ended"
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
		if item.CreatedBy == "" {
			item.CreatedBy = s.subjectFromRequest(r)
		}
		plan.apply = func() { s.applyAlertSilence(s.store.PutAlertSilence(item)) }
		steps = append(steps, plan)
	}
	return steps, problems
}
