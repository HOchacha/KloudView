package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/api"
	"github.com/kloudview/kloudview/apps/server/internal/auth"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

var version = "dev"

func main() {
	addr := getenv("KLOUDVIEW_ADDR", ":8080")
	token := os.Getenv("KLOUDVIEW_ENROLLMENT_TOKEN")
	credentialKey := os.Getenv("KLOUDVIEW_AGENT_CREDENTIAL_KEY")
	if err := validateServerSecrets(token, credentialKey); err != nil {
		slog.Error("invalid server secrets", "error", err)
		os.Exit(1)
	}
	heartbeat, heartbeatErr := api.ParseHeartbeatConfig(os.Getenv("KLOUDVIEW_HEARTBEAT_URL"), os.Getenv("KLOUDVIEW_HEARTBEAT_FAIL_URL"), os.Getenv("KLOUDVIEW_HEARTBEAT_METHOD"), os.Getenv("KLOUDVIEW_HEARTBEAT_INTERVAL"), os.Getenv("KLOUDVIEW_HEARTBEAT_TIMEOUT"))
	if heartbeatErr != nil {
		slog.Error("invalid heartbeat settings", "error", heartbeatErr)
		os.Exit(1)
	}
	trustedProxies, proxiesErr := api.ParseTrustedProxies(os.Getenv("KLOUDVIEW_TRUSTED_PROXIES"))
	runLimits, runLimitsErr := api.ParseRunLimits(
		os.Getenv("KLOUDVIEW_RUN_ACTIONS_PER_HOUR"),
		os.Getenv("KLOUDVIEW_RUN_PARALLEL"),
		os.Getenv("KLOUDVIEW_RUN_STEP_TIMEOUT_SECONDS"),
		os.Getenv("KLOUDVIEW_RUN_TIMEOUT_SECONDS"),
		os.Getenv("KLOUDVIEW_RUN_APPROVAL_SECONDS"),
	)
	if runLimitsErr != nil {
		slog.Error("invalid procedure engine limit", "error", runLimitsErr)
		os.Exit(1)
	}
	if proxiesErr != nil {
		slog.Error("invalid KLOUDVIEW_TRUSTED_PROXIES", "error", proxiesErr)
		os.Exit(1)
	}
	// The zone the site counts its inspection day in: the 09:00 boundaries a
	// judgement sheet covers, and the daily summary's default period. A wrong
	// name would silently judge the wrong 24 hours, so it stops the server
	// rather than falling back.
	siteTimezone, timezoneErr := siteLocation(os.Getenv("KLOUDVIEW_SITE_TIMEZONE"))
	if timezoneErr != nil {
		slog.Error("invalid KLOUDVIEW_SITE_TIMEZONE", "error", timezoneErr)
		os.Exit(1)
	}
	webRoot := os.Getenv("KLOUDVIEW_WEB_ROOT")
	statePath := os.Getenv("KLOUDVIEW_STATE_PATH")
	accessPath := os.Getenv("KLOUDVIEW_ACCESS_STATE_PATH")
	databaseURL := os.Getenv("KLOUDVIEW_DATABASE_URL")
	var database *store.Postgres
	var databaseAccess []byte
	var memory *store.Memory
	var err error
	if databaseURL != "" {
		connectStarted := time.Now()
		startupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		database, err = connectPostgres(startupCtx, databaseURL)
		cancel()
		if err == nil {
			// Connecting includes the migrations, which can lock tables.
			slog.Info("startup load step", "step", "database connected and migrated", "duration", time.Since(connectStarted).Round(time.Millisecond))
		}
		if err == nil {
			memory, databaseAccess, err = database.Load(context.Background())
		}
	} else {
		memory, err = loadState(statePath)
	}
	if err != nil {
		slog.Error("state load failed", "error", err)
		os.Exit(1)
	}
	if database != nil {
		defer database.Close()
	}
	accessEngine := access.NewEngine()
	if len(databaseAccess) > 0 {
		loaded, err := access.RestoreState(databaseAccess)
		if err != nil {
			slog.Error("access state load failed", "error", err)
			os.Exit(1)
		}
		accessEngine = loaded
	} else if database == nil && accessPath != "" {
		loaded, err := access.NewPersistent(accessPath)
		if err != nil {
			slog.Error("access state load failed", "error", err)
			os.Exit(1)
		}
		accessEngine = loaded
	}
	auditRetention := store.AuditRetention{
		MaxAge:     store.AuditRetentionDays(getenvInt("KLOUDVIEW_AUDIT_RETENTION_DAYS", int(store.DefaultAuditRetention.MaxAge.Hours()/24))),
		MaxPeople:  getenvInt("KLOUDVIEW_AUDIT_MAX_EVENTS", store.DefaultAuditRetention.MaxPeople),
		MaxMachine: getenvInt("KLOUDVIEW_AUDIT_MAX_MACHINE_EVENTS", store.DefaultAuditRetention.MaxMachine),
	}
	memory.SetAuditRetention(auditRetention)
	var audit *store.PostgresAudit
	if database != nil {
		audit = database.Audit(auditRetention)
	}
	type seedUser struct{ username, display, password string }
	seedUsers := []seedUser{{"admin", "Administrator", getenv("KLOUDVIEW_ADMIN_PASSWORD", "admin")}}
	for _, seed := range seedUsers {
		existing, exists := memory.UserByUsername(seed.username)
		if exists && existing.PasswordHash != "" {
			continue // already provisioned with a usable credential
		}
		hash, herr := auth.HashPassword(seed.password)
		if herr != nil {
			slog.Error("user seed failed", "username", seed.username, "error", herr)
			os.Exit(1)
		}
		now := time.Now().UTC()
		user := domain.User{ID: "user-" + seed.username, Username: seed.username, DisplayName: seed.display, PasswordHash: hash, Status: "active", CreatedAt: now, UpdatedAt: now}
		if exists { // a record without a usable credential keeps its identity
			user.ID = existing.ID
			user.DisplayName = existing.DisplayName
			user.Status = existing.Status
			user.CreatedAt = existing.CreatedAt
		}
		memory.PutUser(user)
		slog.Info("seeded user", "username", seed.username)
	}
	// Header-based subject fallback is an internal test/automation affordance and
	// is OFF unless explicitly enabled. Production authenticates via session cookie.
	devHeaderAuth := getenv("KLOUDVIEW_DEV_HEADER_AUTH", "false") == "true"
	// An unhardened deployment is indistinguishable from a hardened one at
	// runtime, so each unmet checklist item is named at startup.
	for _, warning := range hardeningWarnings(hardeningConfig{
		AdminPassword: getenv("KLOUDVIEW_ADMIN_PASSWORD", defaultAdminPassword),
		DevHeaderAuth: devHeaderAuth,
		PublicURL:     os.Getenv("KLOUDVIEW_PUBLIC_URL"),
	}) {
		slog.Warn("not production hardened", "item", warning)
	}
	apiServer := api.NewWithAccess(memory, accessEngine, token, webRoot).WithAgentCredentialKey(credentialKey).WithVersion(version).WithDevHeaderAuth(devHeaderAuth).WithAgentReleases(os.Getenv("KLOUDVIEW_AGENT_RELEASE_PATH"), os.Getenv("KLOUDVIEW_AGENT_TARGET_VERSION")).
		WithAgentRollout(os.Getenv("KLOUDVIEW_AGENT_CANARY"), canarySoak()).
		WithInstallOrigin(os.Getenv("KLOUDVIEW_PUBLIC_URL"), trustedProxies).
		WithRunLimits(runLimits).
		WithCredentialDirectory(getenv("KLOUDVIEW_CREDENTIAL_DIR", "/etc/kloudview/credentials")).
		WithSiteTimezone(siteTimezone)
	if database != nil {
		apiServer.WithStorageHealth(database.Ping).WithMetricHistory(database.MetricRange).WithRecentMetrics(database.RecentMetrics).WithPeriodMetrics(database.PeriodMetrics).WithAuditLog(audit).WithLogHistory(database).WithJudgementSheets(database.Sheets()).WithProtection(database.Protection()).WithReadiness(database.Readiness()).WithDRSheets(database.DRSheets()).WithRunbookRuns(database.Runs()).WithDrills(database.Drills()).WithActuatorDeclarations(database.ActuatorDeclarations()).WithDeclarations(database.Declarations()).WithFenceAttempts(database.FenceAttempts())
		memory.KeepLogHistory()
	}
	server := &http.Server{Addr: addr, Handler: apiServer.Handler(), ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go apiServer.WatchConnectivity(ctx)
	go apiServer.SendHeartbeats(ctx, heartbeat)
	go purgeAlertHistory(ctx, memory, alertPurgeInterval)
	// Judged whether or not there is a database: a server with none keeps the
	// verdicts in memory, as it keeps the evidence they are read from, so the
	// DR readiness page answers rather than reading as a fleet nobody has
	// judged. Only the daily sheets need a database, and they are wired above.
	go apiServer.EvaluateReadiness(ctx, readinessInterval)
	var persistDone chan struct{}
	if statePath != "" || database != nil {
		persistDone = make(chan struct{})
		go func() {
			defer close(persistDone)
			persist(ctx, apiServer, memory, accessEngine, database, statePath, accessPath)
		}()
	}
	var auditDone, logHistoryDone chan struct{}
	if database != nil {
		go maintainMetrics(ctx, database)
		auditDone = make(chan struct{})
		go func() {
			defer close(auditDone)
			maintainAudit(ctx, audit)
		}()
		logHistoryDone = make(chan struct{})
		go func() {
			defer close(logHistoryDone)
			writeLogHistory(ctx, apiServer, memory, database)
		}()
		go apiServer.BuildJudgementSheets(ctx, judgementSheetInterval)
		// Pick up where a restart left off before the sweep starts, so a step
		// the record says went out is asked about rather than sent again.
		apiServer.ResumeRunbookRuns(ctx)
		go apiServer.SweepRunbookRuns(ctx, runbookSweepInterval)
	}
	errors := make(chan error, 1)
	slog.Info("server started", "address", addr)
	go func() { errors <- server.ListenAndServe() }()
	if database != nil {
		go loadRecentMetrics(ctx, database, memory)
		go ensureTimeIndexes(ctx, database, timeIndexRetry)
	}
	var serverErr error
	select {
	case err := <-errors:
		if err != nil && err != http.ErrServerClosed {
			slog.Error("server stopped", "error", err)
			serverErr = err
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			slog.Error("server shutdown failed", "error", err)
		}
	}
	stop()
	if persistDone != nil {
		<-persistDone
	}
	finalSaveCtx, cancelFinalSave := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelFinalSave()
	if err := saveState(finalSaveCtx, memory, accessEngine, database, statePath, accessPath); err != nil {
		slog.Error("state save failed", "error", err)
	}
	if audit != nil {
		<-auditDone
		if err := audit.Flush(finalSaveCtx); err != nil {
			slog.Error("audit flush failed", "error", err)
		}
	}
	if logHistoryDone != nil {
		<-logHistoryDone
		if err := flushLogHistory(context.Background(), apiServer, memory, database, 10*time.Second); err != nil {
			slog.Error("log history write failed", "error", err)
		}
	}
	if serverErr != nil {
		os.Exit(1)
	}
}

// publishedSecrets are the placeholder and compose-default values. They are long
// enough to satisfy the length rules, so without naming them a deployment that
// copied .env.example unedited starts on secrets that are in the repository.
var publishedSecrets = map[string]bool{
	"replace-with-random-bootstrap-token":              true,
	"replace-with-independent-random-server-key":       true,
	"replace-with-random-database-password":            true,
	"change-me-admin-password":                         true,
	"local-development-token-change-me":                true,
	"local-development-agent-credential-key-change-me": true,
	"local-development-postgres-password":              true,
}

func validateServerSecrets(enrollmentToken, credentialKey string) error {
	if len(enrollmentToken) < 16 {
		return errors.New("enrollment token must contain at least 16 characters")
	}
	if len(credentialKey) < 32 {
		return errors.New("agent credential key must contain at least 32 characters")
	}
	if credentialKey == enrollmentToken {
		return errors.New("agent credential key must differ from enrollment token")
	}
	if publishedSecrets[enrollmentToken] {
		return errors.New("enrollment token is a published placeholder; set it to a random value")
	}
	if publishedSecrets[credentialKey] {
		return errors.New("agent credential key is a published placeholder; set it to a random value")
	}
	return nil
}

func loadState(path string) (*store.Memory, error) {
	if path == "" {
		return store.NewMemory(), nil
	}
	if _, err := os.Stat(path); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return store.NewPersistent(path)
}

func persist(ctx context.Context, apiServer *api.Server, memory *store.Memory, accessEngine *access.Engine, database *store.Postgres, path, accessPath string) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	reportedDrops := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			err := saveState(ctx, memory, accessEngine, database, path, accessPath)
			if ctx.Err() != nil {
				// Stopping, not failing: the final save follows.
				return
			}
			apiServer.RecordSave(err, time.Now().UTC())
			// A save that keeps failing fills the write queue, and the queue
			// drops its oldest rather than growing without end. Saying so is
			// the difference between missing history and silently missing it.
			if dropped := memory.DroppedMetrics(); dropped > reportedDrops {
				slog.Warn("metric samples dropped: the write queue is full", "total", dropped)
				reportedDrops = dropped
			}
		}
	}
}

// The log history is written on its own clock and connection, never inside
// the state save: a slow or stuck log write must not delay a save, and its
// failure is not a failed save. Each write gets logFlushTimeout; what it did
// not write is retried on the next tick.
const (
	logFlushInterval = 5 * time.Second
	logFlushTimeout  = 30 * time.Second
)

func writeLogHistory(ctx context.Context, apiServer *api.Server, memory *store.Memory, database *store.Postgres) {
	ticker := time.NewTicker(logFlushInterval)
	defer ticker.Stop()
	reportedLost := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if err := flushLogHistory(ctx, apiServer, memory, database, logFlushTimeout); err != nil && ctx.Err() != nil {
			return
		}
		if lost := memory.LogHistoryLost(); lost > reportedLost {
			slog.Warn("log lines aged out of memory before the database took them", "total", lost)
			reportedLost = lost
		}
	}
}

func flushLogHistory(ctx context.Context, apiServer *api.Server, memory *store.Memory, database *store.Postgres, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := database.FlushLogs(ctx, memory)
	apiServer.RecordLogFlush(err, time.Now().UTC())
	return err
}

// recentMetricsRetry is how long a failed read of the last day waits before
// it is tried again. Until one succeeds the server serves the samples that
// arrive, and day-long figures fall back to the database or say they are
// still loading.
const recentMetricsRetry = 30 * time.Second

// loadRecentMetrics reads the last day of samples back once the server is
// serving: production spent 28s on it before answering anything.
func loadRecentMetrics(ctx context.Context, database *store.Postgres, memory *store.Memory) {
	for {
		started := time.Now()
		resources, err := database.LoadRecentMetrics(ctx, memory)
		if err == nil {
			slog.Info("recent metrics loaded in background", "duration", time.Since(started).Round(time.Millisecond), "resources", resources)
			return
		}
		if ctx.Err() != nil {
			return
		}
		slog.Warn("recent metrics load failed; serving live samples", "error", err, "duration", time.Since(started).Round(time.Millisecond), "retryIn", recentMetricsRetry)
		select {
		case <-ctx.Done():
			return
		case <-time.After(recentMetricsRetry):
		}
	}
}

// Metric maintenance runs beside the saves. Pruning deletes what each kind no
// longer keeps and runs hourly. The full rollup sweep repairs what the
// per-save rollup cannot reach; it reads the whole raw window, which on a
// large fleet is minutes of database work, so it runs daily. Both wait until
// a fresh start has settled.
const (
	metricMaintenanceDelay = 15 * time.Minute
	metricPruneInterval    = time.Hour
	rollupSweepInterval    = 24 * time.Hour
)

func maintainMetrics(ctx context.Context, database *store.Postgres) {
	timer := time.NewTimer(metricMaintenanceDelay)
	defer timer.Stop()
	var lastSweep time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		started := time.Now()
		if err := database.PruneLogs(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("log pruning failed", "error", err)
		}
		if err := database.PruneMetrics(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("metric pruning incomplete", "error", err, "duration", time.Since(started).Round(time.Second))
		} else if ctx.Err() == nil {
			slog.Info("metric pruning finished", "duration", time.Since(started).Round(time.Second))
		}
		if time.Since(lastSweep) >= rollupSweepInterval {
			started = time.Now()
			if err := database.SweepRollups(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("metric rollup sweep incomplete", "error", err, "duration", time.Since(started).Round(time.Second))
			} else if ctx.Err() == nil {
				slog.Info("metric rollup sweep finished", "duration", time.Since(started).Round(time.Second))
			}
			lastSweep = time.Now()
		}
		timer.Reset(metricPruneInterval)
	}
}

// The metric tables' time indexes are built after the server is serving, never
// before: on a large database the build takes minutes, and nothing waits on
// it. Until it finishes, pruning and the sweep run on the plans they had
// without it. Another server building them (two overlap during a deploy) holds
// the build lock; this one tries again later, so the build still finishes
// here if that server stops before it does. A failed build is reported and
// tried again at the next start.
const timeIndexRetry = 5 * time.Minute

func ensureTimeIndexes(ctx context.Context, database *store.Postgres, retry time.Duration) {
	for {
		busy, err := database.EnsureTimeIndexes(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Warn("index build failed; pruning and the rollup sweep keep their slower plans until the next start", "error", err)
			return
		}
		if !busy {
			return
		}
		slog.Info("index build skipped: another server holds the build lock", "retry", retry)
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}

// A deleted alert stays in the history an export is built from for
// domain.AlertHistoryRetention. The sweep that drops it runs on its own
// clock, first at start, so it does not wait for anyone to delete another
// alert. One run drops at most alertPurgeBatch, which keeps the store's lock
// short; a backlog is worked off by the runs after it.
const (
	alertPurgeInterval = 10 * time.Minute
	alertPurgeBatch    = 1000
)

// judgementSheetInterval is how often the server looks for an inspection day
// it has no judgement sheet for. The day it is waiting for ends at 09:00 site
// time, so this is how late the sheet can be; every other pass finds the day
// already judged and does nothing.
const judgementSheetInterval = 10 * time.Minute

// readinessInterval is how often every protection group is judged again. A
// verdict is read from evidence the agents refresh every two minutes, and the
// moment it was judged is on the screen beside it, so a minute is how stale the
// answer to "can we recover this now" is ever allowed to be.
const readinessInterval = 1 * time.Minute

// runbookSweepInterval is how often the engine looks at every live execution.
// Five seconds is short enough that a wait, an approval that ran out and a
// node that went quiet are all noticed while an operator is still watching,
// and long enough that eight runs cost the database almost nothing.
const runbookSweepInterval = 5 * time.Second

func purgeAlertHistory(ctx context.Context, memory *store.Memory, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		if purged := memory.PurgeDeletedAlerts(time.Now().UTC().Add(-domain.AlertHistoryRetention), alertPurgeBatch); purged > 0 {
			slog.Info("deleted alerts past retention purged", "count", purged)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Audit events wait in memory at most auditFlushInterval before they are
// written, and that is what a crash loses. Pruning by age is cheap on the
// timestamp index and runs hourly, first at start.
const (
	auditFlushInterval = time.Second
	auditPruneInterval = time.Hour
)

func maintainAudit(ctx context.Context, audit *store.PostgresAudit) {
	flush := time.NewTicker(auditFlushInterval)
	defer flush.Stop()
	prune := time.NewTicker(auditPruneInterval)
	defer prune.Stop()
	pruneAudit := func() {
		if deleted, err := audit.Prune(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("audit pruning failed", "error", err)
		} else if deleted > 0 {
			slog.Info("audit events past retention deleted", "count", deleted)
		}
	}
	pruneAudit()
	failing := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-prune.C:
			pruneAudit()
		case <-flush.C:
			// Logged when writes start failing and when they recover, not
			// every second in between.
			err := audit.Flush(ctx)
			if err != nil && !failing && ctx.Err() == nil {
				slog.Error("audit write failed; events are held in memory until it recovers", "error", err)
			} else if err == nil && failing {
				slog.Info("audit writes recovered")
			}
			failing = err != nil
		}
	}
}

func saveState(ctx context.Context, memory *store.Memory, accessEngine *access.Engine, database *store.Postgres, path, accessPath string) error {
	if database != nil {
		accessData, err := accessEngine.MarshalState()
		if err != nil {
			return err
		}
		return database.Save(ctx, memory, accessData)
	}
	if path != "" {
		if err := memory.Save(path); err != nil {
			return err
		}
	}
	if accessPath != "" {
		return accessEngine.Save(accessPath)
	}
	return nil
}

func connectPostgres(ctx context.Context, databaseURL string) (*store.Postgres, error) {
	var lastErr error
	for ctx.Err() == nil {
		database, err := store.OpenPostgres(ctx, databaseURL)
		if err == nil {
			defaults := store.MetricRetention{
				RawDays:    getenvInt("KLOUDVIEW_METRIC_RAW_DAYS", 30),
				RollupDays: getenvInt("KLOUDVIEW_METRIC_ROLLUP_DAYS", 400),
			}
			policy, err := store.ParseRetention(getenv("KLOUDVIEW_METRIC_RETENTION", store.DefaultKindRetention), defaults)
			if err != nil {
				database.Close()
				return nil, err
			}
			return database.WithRetention(defaults.RawDays, defaults.RollupDays, getenvInt("KLOUDVIEW_METRIC_ROLLUP_SECONDS", 60)).WithKindRetention(policy.ByKind).
				WithLogRetention(getenvInt("KLOUDVIEW_LOG_RETENTION_DAYS", store.DefaultLogRetentionDays)), nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	return nil, lastErr
}

func getenvInt(key string, fallback int) int {
	if value, err := strconv.Atoi(os.Getenv(key)); err == nil && value > 0 {
		return value
	}
	return fallback
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// canarySoak is how long the canary must hold a new agent build before the rest
// of the fleet is offered it. Zero leaves the choice to the rollout default.
func canarySoak() time.Duration {
	value, err := time.ParseDuration(os.Getenv("KLOUDVIEW_AGENT_CANARY_SOAK"))
	if err != nil || value <= 0 {
		return 0
	}
	return value
}

// siteLocation reads the site's zone. An empty name is the server's own zone,
// which is what the exports used before the setting existed.
func siteLocation(name string) (*time.Location, error) {
	if strings.TrimSpace(name) == "" {
		return time.Local, nil
	}
	return time.LoadLocation(strings.TrimSpace(name))
}
