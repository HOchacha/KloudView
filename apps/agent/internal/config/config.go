package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ServerURL       string
	EnrollmentToken string
	StatePath       string
	Interval        time.Duration
	AllowedServices []string
	TerminalEnabled bool
	// LogStreamEnabled follows the journal continuously. On by default: a node
	// that loses power cannot be asked afterwards what went wrong, so the
	// evidence has to already be on the server.
	LogStreamEnabled bool
	AutoUpdate       bool
	TerminalUser     string
	// SpoolMaxBytes bounds the metrics kept on disk through an outage; 0
	// keeps none.
	SpoolMaxBytes int64
	// RunbookLedgerMax is the most finished recovery-procedure steps the agent
	// remembers, so a redelivered step is answered instead of run again; 0
	// keeps none, which also stops the agent advertising "runbook" at all.
	RunbookLedgerMax int
	// ServerCAPath is the PEM of the CA that signed the server's certificate.
	// Set, it is the only root the agent will accept, so a public CA cannot
	// vouch for something standing in for the server. Empty uses the system
	// roots.
	ServerCAPath string
	// AllowInsecureHTTP lets the agent start against an http:// server. It is
	// off, because on that connection anyone on the path can read the agent's
	// credential and hand it commands or a binary.
	AllowInsecureHTTP bool
}

func Load() Config {
	// "-5s" and "0s" parse cleanly, so the error alone is not enough: the main
	// loop passes this to time.NewTicker, which panics on a non-positive value.
	interval, err := time.ParseDuration(getenv("KLOUDVIEW_INTERVAL", "10s"))
	if err != nil || interval <= 0 {
		interval = 10 * time.Second
	}
	services := []string{}
	for _, service := range strings.Split(os.Getenv("KLOUDVIEW_ALLOWED_SERVICES"), ",") {
		if value := strings.TrimSpace(service); value != "" {
			services = append(services, value)
		}
	}
	spoolMB, err := strconv.ParseInt(getenv("KLOUDVIEW_SPOOL_MAX_MB", "64"), 10, 64)
	if err != nil || spoolMB < 0 {
		spoolMB = 64
	}
	// A step the ledger has forgotten is a step a redelivery runs twice, so an
	// unreadable or negative bound falls back to the default rather than to
	// nothing. Only an explicit 0 turns the ledger off.
	ledgerMax, err := strconv.Atoi(getenv("KLOUDVIEW_RUNBOOK_LEDGER_MAX", "2000"))
	if err != nil || ledgerMax < 0 {
		ledgerMax = 2000
	}
	return Config{SpoolMaxBytes: spoolMB << 20, RunbookLedgerMax: ledgerMax, ServerURL: getenv("KLOUDVIEW_SERVER_URL", "http://127.0.0.1:8080"), EnrollmentToken: os.Getenv("KLOUDVIEW_ENROLLMENT_TOKEN"), StatePath: getenv("KLOUDVIEW_STATE_PATH", "/var/lib/kloudview/agent.json"), Interval: interval, AllowedServices: services, TerminalEnabled: strings.EqualFold(os.Getenv("KLOUDVIEW_TERMINAL_ENABLED"), "true"), TerminalUser: os.Getenv("KLOUDVIEW_TERMINAL_USER"), AutoUpdate: strings.EqualFold(os.Getenv("KLOUDVIEW_AUTO_UPDATE"), "true"), LogStreamEnabled: !strings.EqualFold(os.Getenv("KLOUDVIEW_LOG_STREAM"), "false"), ServerCAPath: strings.TrimSpace(os.Getenv("KLOUDVIEW_SERVER_CA")), AllowInsecureHTTP: strings.EqualFold(os.Getenv("KLOUDVIEW_ALLOW_INSECURE_HTTP"), "true")}
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
