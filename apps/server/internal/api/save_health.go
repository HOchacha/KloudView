package api

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// saveFailuresReported is how many saves in a row must fail before healthz and
// the alert say so. Saves run every five seconds, so three is fifteen seconds
// of changes at risk: long enough that a dropped connection or a database
// restart, which the next save rides out, raises nothing, and short enough to
// be reported before Docker's own check (three misses ten seconds apart)
// would notice anything at all.
const saveFailuresReported = 3

const saveAlertPrefix = "alert-state-save-"

// saveHealth is the persistence loop's record of how its saves are going.
type saveHealth struct {
	failures int
	since    time.Time
	alertID  string
	// Whether an alert left firing by an earlier process has been resolved.
	reconciled bool
}

// RecordSave takes the outcome of each periodic save. A failure is logged
// when the run of them starts and again when a save succeeds, not on every
// attempt; at saveFailuresReported in a row, healthz reports it and a
// built-in alert fires until the next save succeeds.
func (s *Server) RecordSave(err error, now time.Time) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	health := &s.saveHealth
	if err != nil {
		health.failures++
		if health.failures == 1 {
			health.since = now
			slog.Error("state save failing", "error", err)
		}
		if health.failures == saveFailuresReported {
			health.alertID = fmt.Sprintf("%s%d", saveAlertPrefix, health.since.UnixNano())
			s.store.PutAlert(domain.Alert{
				ID:        health.alertID,
				Name:      "State is not being saved",
				Severity:  "critical",
				Status:    "firing",
				Summary:   fmt.Sprintf("%d saves in a row failed since %s; changes made since then are lost if the server stops. Last error: %v", health.failures, health.since.Format(time.RFC3339), err),
				StartedAt: health.since,
				UpdatedAt: now,
			})
		}
		return
	}
	if health.failures > 0 {
		slog.Info("state save recovered", "failures", health.failures, "duration", now.Sub(health.since).Round(time.Second))
	}
	if health.alertID != "" || !health.reconciled {
		// Every one still open, so one raised before a restart, saved by the
		// save that ended that run, is resolved too.
		for _, alert := range s.store.ListAlerts() {
			if !strings.HasPrefix(alert.ID, saveAlertPrefix) || alert.Status == "resolved" {
				continue
			}
			alert.Status = "resolved"
			alert.UpdatedAt = now
			alert.ResolvedAt = &now
			alert.Summary += fmt.Sprintf("; saving resumed after %s", now.Sub(alert.StartedAt).Round(time.Second))
			s.store.PutAlert(alert)
		}
	}
	s.saveHealth = saveHealth{reconciled: true}
}

// saveFailing reports a run of failed saves long enough to report.
func (s *Server) saveFailing() bool {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	return s.saveHealth.failures >= saveFailuresReported
}

// logFlushHealth is the log history writer's record, kept apart from the
// state saves': a log write that fails loses log history, not state, so it
// never makes healthz fail or the heartbeat say the server is not saving.
type logFlushHealth struct {
	failures int
	since    time.Time
}

// RecordLogFlush takes the outcome of each log history write. A run of
// failures is logged when it starts and when it ends, and healthz names it
// once it reaches saveFailuresReported.
func (s *Server) RecordLogFlush(err error, now time.Time) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	health := &s.logFlushHealth
	if err != nil {
		health.failures++
		if health.failures == 1 {
			health.since = now
			slog.Warn("log history write failing", "error", err)
		}
		return
	}
	if health.failures > 0 {
		slog.Info("log history write recovered", "failures", health.failures, "duration", now.Sub(health.since).Round(time.Second))
	}
	*health = logFlushHealth{}
}

// logHistoryFailing reports a run of failed log history writes long enough
// to report.
func (s *Server) logHistoryFailing() bool {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	return s.logFlushHealth.failures >= saveFailuresReported
}
