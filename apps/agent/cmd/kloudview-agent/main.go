package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/kloudview/kloudview/apps/agent/internal/actuator"
	"github.com/kloudview/kloudview/apps/agent/internal/client"
	"github.com/kloudview/kloudview/apps/agent/internal/config"
	"github.com/kloudview/kloudview/apps/agent/internal/executor"
	"github.com/kloudview/kloudview/apps/agent/internal/identity"
	"github.com/kloudview/kloudview/apps/agent/internal/inventory"
	"github.com/kloudview/kloudview/apps/agent/internal/ledger"
	"github.com/kloudview/kloudview/apps/agent/internal/logstream"
	"github.com/kloudview/kloudview/apps/agent/internal/metrics"
	"github.com/kloudview/kloudview/apps/agent/internal/probe"
	"github.com/kloudview/kloudview/apps/agent/internal/protection"
	"github.com/kloudview/kloudview/apps/agent/internal/selfupdate"
	"github.com/kloudview/kloudview/apps/agent/internal/spool"
)

var version = "dev"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(version)
		return
	}
	// The privileged helper. This is the same binary: the installer copies it
	// to a root-owned path the agent account cannot write and runs it from a
	// root-owned unit, which is why the agent's self-update cannot replace it.
	// Nothing below this line runs in that process, and nothing in that
	// process talks to the server.
	if len(os.Args) > 1 && os.Args[1] == "actuator" {
		os.Exit(actuator.Main(os.Args[2:], os.Stdout, os.Stderr))
	}
	cfg := config.Load()
	// Before anything reaches the network: who the server is, and whether this
	// connection may be read by anyone on the path. A refusal here is a
	// configuration the operator has to fix, so it names the fix.
	trust, err := client.NewTrust(cfg.ServerURL, cfg.ServerCAPath, cfg.AllowInsecureHTTP)
	if err != nil {
		slog.Error("agent not started", "error", err)
		os.Exit(1)
	}
	for _, warning := range trust.Warnings() {
		slog.Warn(warning)
	}
	// What this build will install a binary on the strength of. Stated at
	// startup rather than at the first refusal, so an operator who turned
	// self-update on learns straight away that this build cannot check a
	// signature and will therefore install nothing.
	keys, err := selfupdate.EmbeddedKeys()
	if err != nil {
		slog.Error("agent not started", "error", err)
		os.Exit(1)
	}
	if cfg.AutoUpdate && keys.Empty() {
		slog.Warn("self-update is on but this build embeds no release key; every update will be refused as no_release_key")
	}
	updater := selfupdate.NewUpdater(keys)
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	applied := &probe.Applied{}
	pings := probe.NewRunner()
	go pings.Run(ctx)
	// Recovery evidence is read on a goroutine of its own, because a wedged
	// database or a backup repository on the far side of a WAN link would
	// otherwise stop this loop sending the heartbeat that decides whether
	// the node looks alive.
	protections := protection.NewRunner()
	go protections.Run(ctx)
	host := collectInventory(applied, pings, cfg.AllowedServices)
	// The ledger opens before the first report: whether it is open decides a
	// capability, and the capability travels with the enrollment.
	book := openLedger(cfg)
	// Whether this host has a privileged helper decides a capability too, and
	// so decides whether the server will send it a procedure that needs one.
	// A host without it is refused before a run starts, with what to install.
	helper := actuator.NewClient(cfg.ActuatorSocket)
	installed := helper.Installed()
	if !installed {
		helper = nil
		slog.Info("no actuator on this host; procedures that stop a service, promote a standby or move an address will be refused before they start",
			"socket", cfg.ActuatorSocket, "install", "reinstall the agent with --actuator")
	} else {
		slog.Info("actuator found", "socket", cfg.ActuatorSocket)
	}
	api := client.New(cfg.ServerURL, cfg.EnrollmentToken, version, cfg.TerminalEnabled, cfg.LogStreamEnabled, trust).
		WithRunbookLedger(book != nil).WithActuator(installed)
	runner := executor.New(cfg.AllowedServices).WithTerminalUser(cfg.TerminalUser).WithActuator(helper)
	collector := metrics.NewCollector()
	agentID, nodeID := establishIdentity(ctx, api, host, cfg)
	// A restore drill record goes to the server by its own route. The agent
	// forwards it exactly as the privileged helper wrote it: what a drill
	// proved is the helper's to record and the server's to judge, and this
	// process neither parses it nor adds to it.
	runner.WithDrillReporting(func(drillNodeID, groupID string, record json.RawMessage) error {
		if drillNodeID == "" {
			drillNodeID = nodeID
		}
		return api.Drill(agentID, drillNodeID, groupID, record)
	})
	if cfg.TerminalEnabled {
		go maintainTerminalStream(ctx, api, runner, agentID)
	}
	// The first inventory goes out before any heartbeat, so it carries no
	// token and claims nothing about when it was collected. No procedure is
	// under way at that point either.
	if err := api.Inventory(agentID, host, ""); err != nil {
		slog.Warn("inventory failed", "error", err)
	}
	logs := logstream.NewCollector(logstream.DefaultLimits, nil)
	cursorPath := journalCursorPath(cfg.StatePath)
	if cfg.LogStreamEnabled {
		go logstream.Run(ctx, logs, readJournalCursor(cursorPath))
	}
	outbox := spool.NewOutbox(openSpool(cfg), func(request spool.Request) error { return api.Send(agentID, request) }, client.Retryable)
	lastInventory := time.Now()
	lastLogReport := time.Now()
	// Zero, so the first round asks: what a host allows is the one thing an
	// operator wants to see as soon as the agent is up.
	var lastDeclaration time.Time
	metricReady := false
	// factsToken is the server's clock as of this agent's last heartbeat. What
	// the agent collects while holding it was collected after the server
	// minted it, which is the whole of the proof: the agent could not have
	// been given it earlier.
	factsToken := ""
	// windowToken is the token held when the interval the next sample covers
	// opened. A tick's readings are rates over that interval, so only a token
	// from before it opened says the whole interval came after that instant.
	windowToken := ""
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	for {
		beat, err := api.Heartbeat(agentID, nodeID, host)
		if err == nil {
			factsToken = beat.FactsToken
			// An action has just touched this host and the server is waiting
			// to hear what it did. Collecting on the five minute cadence
			// would have it wait minutes for an answer that takes a second.
			if beat.CollectInventory {
				lastInventory = time.Time{}
			}
			adoptCredential(cfg.StatePath, api, agentID, nodeID, beat)
			applyUpdate(cfg, updater, api, beat)
			// A changed config, or a refusal, is reported on this tick so
			// the node shows it within a heartbeat, not in five minutes.
			if len(beat.Config) > 0 && string(beat.Config) != "null" && applied.Apply(beat.Config) {
				if applied.Error != "" {
					slog.Warn("collection config refused", "error", applied.Error)
				}
				pings.Set(applied.Config.Ping)
				lastInventory = time.Time{}
			}
		} else {
			slog.Warn("heartbeat failed", "error", err)
			if client.RequiresEnrollment(err) {
				if cfg.EnrollmentToken == "" {
					slog.Error("re-enrollment token required")
				} else {
					agentID, nodeID = enroll(ctx, api, host)
					persistIdentity(cfg.StatePath, api, agentID, nodeID)
					lastInventory = time.Time{}
				}
			}
		}
		var live []spool.Request
		if metricReady {
			sample := collector.Collect()
			sample.Add(pings.Readings())
			live = append(live, client.MetricRequest(nodeID, time.Now(), sample, windowToken))
		} else {
			metricReady = true
		}
		// From here the next interval is open, and what it will report was
		// collected after the token the agent holds now.
		windowToken = factsToken
		if operation, err := api.ClaimOperation(agentID); err != nil {
			slog.Warn("operation claim failed", "error", err)
		} else if operation != nil {
			done := settleOperation(book, runner.Run, *operation)
			if err := api.CompleteOperation(agentID, operation.ID, done.status, done.result, done.failure, done.repeat, done.unknown); err != nil {
				slog.Warn("operation completion failed", "error", err)
			}
		}
		if cfg.TerminalEnabled {
			if command, err := api.ClaimTerminalCommand(agentID); err != nil {
				slog.Warn("terminal claim failed", "error", err)
			} else if command != nil {
				output, runErr := runner.RunTerminal(command.Command)
				status, commandError := "succeeded", ""
				if runErr != nil {
					status, commandError = "failed", runErr.Error()
				}
				if err := api.CompleteTerminalCommand(agentID, command.ID, status, output, commandError); err != nil {
					slog.Warn("terminal completion failed", "error", err)
				}
			}
		}
		if ids := containerIDs(host); len(ids) > 0 {
			if stats := inventory.ContainerCgroupStats(ids); len(stats) > 0 {
				live = append(live, client.ContainerMetricsRequest(nodeID, time.Now(), stats))
			}
		}
		// Guests are read every tick, not on the inventory's five-minute cycle:
		// libvirt reports counters, and a rate needs readings close enough
		// together to mean something.
		if len(host.VMs) > 0 {
			if stats := inventory.VirtualMachineStats(); len(stats) > 0 {
				live = append(live, client.VirtualMachineMetricsRequest(nodeID, time.Now(), stats))
			}
		}
		// Processes are read every tick for the same reason guests are: /proc
		// reports CPU as a counter, and only two readings close together make
		// a rate. Not every process gets one — the collector ships the
		// heaviest, and the console says so for the rest.
		if stats := inventory.ProcessStatistics(host.MemoryBytes); len(stats) > 0 {
			live = append(live, client.ProcessMetricsRequest(nodeID, time.Now(), stats))
		}
		outbox.Ship(live)
		// A window holding lines goes out on the next tick; an empty one waits
		// out the interval, because all it carries is counters.
		if cfg.LogStreamEnabled && (logs.Pending() > 0 || time.Since(lastLogReport) >= time.Minute) {
			batch := logs.Flush(time.Now().UTC())
			if err := api.Logs(agentID, nodeID, batch); err != nil {
				slog.Warn("log report failed", "error", err)
			} else {
				// Only after the server has the window: the cursor is where the
				// next reader resumes, so recording it early would drop lines.
				writeJournalCursor(cursorPath, batch.Cursor)
			}
			lastLogReport = time.Now()
		}
		if report, ok := protections.Pending(); ok {
			switch {
			case !protection.Fits(report):
				// Sending it would be refused every round for as long as the
				// node declares this much, so it is said once here instead.
				slog.Warn("protection report is larger than the server takes and was not sent", "databases", len(report.Databases), "backups", len(report.Backups))
				protections.Delivered(report.ObservedAt)
			default:
				if err := api.Protection(agentID, nodeID, report); err != nil {
					slog.Warn("protection report failed", "error", err)
				} else {
					protections.Delivered(report.ObservedAt)
				}
			}
		}
		// What this host's privileged helper says it allows, so a failover plan
		// can tell an operator before the night it matters that the promote it
		// would send will be refused here.
		if helper != nil && time.Since(lastDeclaration) >= declarationInterval {
			lastDeclaration = time.Now()
			reportDeclaration(ctx, api, helper, agentID, nodeID)
		}
		if pings.Changed() || time.Since(lastInventory) >= 5*time.Minute {
			// The token is read before the host is, so what is collected was
			// collected after the server minted it.
			collected := factsToken
			host = collectInventory(applied, pings, cfg.AllowedServices)
			if err := api.Inventory(agentID, host, collected); err != nil {
				slog.Warn("inventory failed", "error", err)
			} else {
				lastInventory = time.Now()
			}
		}
		select {
		case <-ctx.Done():
			slog.Info("agent stopped")
			return
		case <-ticker.C:
		}
	}
}

// declarationInterval is how often the agent asks the actuator what its
// declaration allows, and declarationTimeout how long it waits for the answer.
//
// The interval is longer than the actuator's own fifteen-minute idle exit on
// purpose. The helper is socket-activated and stops when nothing has asked it
// for anything, so a poll inside that window would keep a privileged process up
// on every host for good; at this cadence it comes up, answers, and goes back
// to sleep. What is being read changes when somebody edits a root-owned file,
// so a plan is out of date by at most this long, and an operator who has just
// written the file reads `actuator check` on the host for the answer now.
//
// The timeout is far shorter than the client's own, because this read happens
// on the loop that sends the heartbeat: a helper that has wedged must cost a
// round, not the minutes that decide whether this node still looks alive.
const (
	declarationInterval = 30 * time.Minute
	declarationTimeout  = 30 * time.Second
)

// reportDeclaration asks this host's helper what its declaration allows and
// tells the server.
//
// A helper that did not answer is reported as nothing at all. The server then
// says nobody has said what this host allows, which is true, rather than that
// this host allows nothing, which would send an operator to rewrite a file that
// may be perfectly right. The two are not the same problem and do not have the
// same fix: one is a helper to reinstall, the other a declaration to write.
func reportDeclaration(ctx context.Context, api *client.Client, helper *actuator.Client, agentID, nodeID string) {
	ctx, cancel := context.WithTimeout(ctx, declarationTimeout)
	defer cancel()
	declared, err := helper.Declaration(ctx)
	if err != nil {
		slog.Warn("this host's actuator did not say what it allows; the server is told nothing about this host rather than that it allows nothing",
			"error", err)
		return
	}
	if err := api.ActuatorDeclaration(agentID, nodeID, declared, time.Now().UTC()); err != nil {
		slog.Warn("actuator declaration report failed", "error", err)
		return
	}
	slog.Info("actuator declaration reported", "state", declared.State, "digest", declared.Digest,
		"services", len(declared.Services), "clusters", len(declared.Clusters), "addresses", len(declared.Addresses))
}

// collectInventory is the host's inventory with what the server's config
// asks for: the kernel parameters its rules name, the config's state, and
// the state of probing. The allow list travels with it because the node is
// the only thing that knows what it will restart.
func collectInventory(applied *probe.Applied, pings *probe.Runner, allowedServices []string) inventory.Host {
	host := inventory.Collect(allowedServices)
	host.Sysctls = inventory.ReadSysctls(applied.Config.Sysctl.Keys)
	host.Probes = applied.Report()
	pings.Report(host.Probes)
	return host
}

// journalCursorPath sits beside the agent identity, in the state directory the
// unit already creates with restricted ownership.
func journalCursorPath(statePath string) string {
	if statePath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(statePath), "journal-cursor")
}

func readJournalCursor(path string) string {
	if path == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func writeJournalCursor(path, cursor string) {
	if path == "" || cursor == "" {
		return
	}
	if err := os.WriteFile(path, []byte(cursor), 0o600); err != nil {
		slog.Warn("journal cursor save failed", "error", err)
	}
}

// openSpool opens the metric spool beside the agent identity, in the state
// directory the unit leaves writable. A spool that cannot be opened is a
// warning, not a stop: live metrics still go out, they are just not kept
// through an outage.
func openSpool(cfg config.Config) *spool.Spool {
	if cfg.SpoolMaxBytes <= 0 || cfg.StatePath == "" {
		slog.Info("metric spool disabled")
		return nil
	}
	dir := filepath.Join(filepath.Dir(cfg.StatePath), "spool")
	kept, err := spool.Open(dir, cfg.SpoolMaxBytes)
	if err != nil {
		slog.Warn("metric spool unavailable; metrics an outage interrupts are lost", "dir", dir, "error", err)
		return nil
	}
	if kept.Len() > 0 {
		slog.Info("metric spool holds requests from before the restart", "requests", kept.Len(), "bytes", kept.Bytes())
	}
	return kept
}

// openLedger opens the record of finished procedure steps beside the agent
// identity, in the state directory the unit leaves writable. A ledger that
// cannot be opened is a warning, not a stop: the agent goes on collecting and
// simply does not advertise "runbook", so the server sends it no procedure
// step rather than sending one to a host that could run it twice.
func openLedger(cfg config.Config) *ledger.Ledger {
	if cfg.RunbookLedgerMax <= 0 || cfg.StatePath == "" {
		slog.Info("runbook ledger disabled; this agent will not be sent procedure steps")
		return nil
	}
	dir := filepath.Join(filepath.Dir(cfg.StatePath), "runbook-ledger")
	book, err := ledger.Open(dir, cfg.RunbookLedgerMax)
	if err != nil {
		slog.Warn("runbook ledger unavailable; this agent will not be sent procedure steps", "dir", dir, "error", err)
		return nil
	}
	if book.Len() > 0 {
		slog.Info("runbook ledger holds steps finished before the restart", "steps", book.Len(), "drops", book.Drops())
	}
	return book
}

// containerIDs are the runtime IDs from the last inventory; cgroup readings are
// taken every tick while the container list refreshes on the slower cycle.
func containerIDs(host inventory.Host) []string {
	ids := make([]string, 0, len(host.Containers))
	for _, container := range host.Containers {
		if container.ID != "" {
			ids = append(ids, container.ID)
		}
	}
	return ids
}

func maintainTerminalStream(ctx context.Context, api *client.Client, runner *executor.Executor, agentID string) {
	for ctx.Err() == nil {
		if err := api.TerminalStream(ctx, agentID, runner.ServeTerminalStream); err != nil && ctx.Err() == nil {
			slog.Warn("terminal stream disconnected", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// adoptCredential stores a credential the server rotated to. The previous one
// stays valid server-side until this one is used, so a failed write is not
// fatal: the next heartbeat simply presents the old value again.
func adoptCredential(statePath string, api *client.Client, agentID, nodeID string, beat client.HeartbeatResponse) {
	if beat.Credential == "" || beat.Credential == api.Credential() {
		return
	}
	if err := identity.Save(statePath, identity.State{AgentID: agentID, NodeID: nodeID, Credential: beat.Credential}); err != nil {
		slog.Warn("credential rotation not persisted", "error", err)
		return
	}
	api.SetCredential(beat.Credential)
	slog.Info("agent credential rotated")
}

// applyUpdate replaces this binary when the server advertises a different
// build, an offline release key signed it, and KLOUDVIEW_AUTO_UPDATE is on.
// The process exits so the service manager restarts it; the previous build is
// kept beside the new one.
//
// Nothing the server says is taken on trust. The signature is checked before
// the download, so a build this agent will not install costs a heartbeat
// rather than a transfer, and the digest the download is then checked against
// is one the key holder attested to rather than one the server chose.
func applyUpdate(cfg config.Config, updater *selfupdate.Updater, api *client.Client, beat client.HeartbeatResponse) {
	if !cfg.AutoUpdate {
		return
	}
	decision := updater.Next(version, beat.TargetVersion, beat.Releases)
	if decision.Refusal != "" {
		slog.Warn("agent update refused", "reason", decision.Refusal, "from", version,
			"to", beat.TargetVersion, "arch", runtime.GOARCH, "sha256", decision.Release.SHA256)
		return
	}
	if !decision.Install {
		return
	}
	release := decision.Release
	slog.Info("agent update available", "from", version, "to", beat.TargetVersion, "arch", release.Arch)
	body, err := api.DownloadRelease(release)
	if err != nil {
		slog.Warn("agent update download failed", "error", err)
		return
	}
	defer body.Close()
	if err := selfupdate.Apply(release, body); err != nil {
		// A refusal is about the build and will not pass next time, so the
		// updater is told; anything else is about this host and is retried.
		if reason := selfupdate.ReasonOf(err); reason != "" {
			updater.Refuse(version, beat.TargetVersion, release, reason)
			slog.Warn("agent update refused", "reason", reason, "from", version,
				"to", beat.TargetVersion, "arch", release.Arch, "sha256", release.SHA256, "error", err)
			return
		}
		slog.Warn("agent update failed", "error", err)
		return
	}
	slog.Info("agent updated, restarting", "version", beat.TargetVersion)
	os.Exit(0)
}

func establishIdentity(ctx context.Context, api *client.Client, host inventory.Host, cfg config.Config) (string, string) {
	state, err := identity.Load(cfg.StatePath)
	if err == nil {
		api.SetCredential(state.Credential)
		if _, heartbeatErr := api.Heartbeat(state.AgentID, state.NodeID, host); heartbeatErr == nil || !client.RequiresEnrollment(heartbeatErr) {
			slog.Info("agent identity restored", "agent", state.AgentID, "node", state.NodeID)
			return state.AgentID, state.NodeID
		}
		slog.Warn("stored agent identity rejected")
	} else if !os.IsNotExist(err) {
		slog.Warn("agent identity load failed", "error", err)
	}
	if cfg.EnrollmentToken == "" {
		slog.Error("enrollment token required")
		os.Exit(1)
	}
	agentID, nodeID := enroll(ctx, api, host)
	persistIdentity(cfg.StatePath, api, agentID, nodeID)
	return agentID, nodeID
}

func persistIdentity(path string, api *client.Client, agentID, nodeID string) {
	if err := identity.Save(path, identity.State{AgentID: agentID, NodeID: nodeID, Credential: api.Credential()}); err != nil {
		slog.Error("agent identity save failed", "error", err)
	}
}

func enroll(ctx context.Context, api *client.Client, host inventory.Host) (string, string) {
	delay := time.Second
	for {
		agentID, nodeID, err := api.Enroll(host)
		if err == nil {
			slog.Info("agent enrolled", "agent", agentID, "node", nodeID)
			return agentID, nodeID
		}
		slog.Warn("enrollment failed", "error", err, "retry", delay)
		select {
		case <-ctx.Done():
			os.Exit(0)
		case <-time.After(delay + time.Duration(rand.IntN(500))*time.Millisecond):
		}
		if delay < 30*time.Second {
			delay *= 2
		}
	}
}
