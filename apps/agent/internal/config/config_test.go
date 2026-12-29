package config

import (
	"testing"
	"time"
)

// The three feature flags do not default the same way, and each default is a
// deliberate posture: collection on unless refused, code execution off unless
// granted. A flag that flips its default silently changes what an installed
// agent does on every host, so the defaults are pinned here.
func TestFlagDefaultsMatchTheirIntendedPosture(t *testing.T) {
	config := Load()
	if !config.LogStreamEnabled {
		t.Error("log streaming must be on unless it is explicitly refused")
	}
	if config.AutoUpdate {
		t.Error("auto-update must be off unless it is explicitly granted: it lets the server put code on a host")
	}
	if config.TerminalEnabled {
		t.Error("terminal must be off unless it is explicitly granted")
	}
}

// The bound is how many finished procedure steps the agent remembers. A step
// it has forgotten is a step a redelivery runs twice, so the default is
// generous; zero turns the ledger off, and with it the agent's claim that it
// can run a procedure at all.
func TestTheRunbookLedgerBoundDefaultsAndIsTurnedOffByZero(t *testing.T) {
	for _, testCase := range []struct {
		value string
		want  int
	}{
		{"", 2000},
		{"0", 0},
		{"1", 1},
		{"50000", 50000},
		{"-1", 2000},
		{"many", 2000},
	} {
		t.Setenv("KLOUDVIEW_RUNBOOK_LEDGER_MAX", testCase.value)
		if got := Load().RunbookLedgerMax; got != testCase.want {
			t.Errorf("KLOUDVIEW_RUNBOOK_LEDGER_MAX=%q gave %d, want %d", testCase.value, got, testCase.want)
		}
	}
}

func TestLogStreamIsRefusedOnlyByAnExplicitFalse(t *testing.T) {
	for _, testCase := range []struct {
		value string
		want  bool
	}{
		{"false", false},
		{"FALSE", false},
		{"False", false},
		{"true", true},
		{"", true},
		{"0", true},  // not the word "false"
		{"no", true}, // not the word "false"
	} {
		t.Setenv("KLOUDVIEW_LOG_STREAM", testCase.value)
		if got := Load().LogStreamEnabled; got != testCase.want {
			t.Errorf("KLOUDVIEW_LOG_STREAM=%q gave %v, want %v", testCase.value, got, testCase.want)
		}
	}
}

// Auto-update is the flag that lets the server replace the binary on a host.
// Anything short of an explicit "true" must leave it off.
func TestAutoUpdateIsGrantedOnlyByAnExplicitTrue(t *testing.T) {
	for _, value := range []string{"", "false", "1", "yes", "TRUE!", "  true"} {
		t.Setenv("KLOUDVIEW_AUTO_UPDATE", value)
		if Load().AutoUpdate {
			t.Errorf("KLOUDVIEW_AUTO_UPDATE=%q enabled self-update", value)
		}
	}
	for _, value := range []string{"true", "TRUE", "True"} {
		t.Setenv("KLOUDVIEW_AUTO_UPDATE", value)
		if !Load().AutoUpdate {
			t.Errorf("KLOUDVIEW_AUTO_UPDATE=%q did not enable self-update", value)
		}
	}
}

// The service allowlist arrives as one comma-separated variable and is the
// only thing bounding what the console can restart.
func TestAllowedServicesIsParsedAndTrimmed(t *testing.T) {
	t.Setenv("KLOUDVIEW_ALLOWED_SERVICES", " containerd.service , ,docker.service,  ")
	services := Load().AllowedServices
	if len(services) != 2 || services[0] != "containerd.service" || services[1] != "docker.service" {
		t.Fatalf("services = %#v", services)
	}
	t.Setenv("KLOUDVIEW_ALLOWED_SERVICES", "")
	if got := Load().AllowedServices; len(got) != 0 {
		t.Fatalf("an unset allowlist must grant nothing, got %#v", got)
	}
}

// The main loop hands this to time.NewTicker, which panics on a non-positive
// duration -- and "-5s" and "0s" parse without error, so checking only the
// parse error let one typo crash-loop the agent on every host it reached.
func TestIntervalFallsBackWhenUnusable(t *testing.T) {
	for _, value := range []string{"", "soon", "-5s", "0s", "0", "-1h", "10"} {
		t.Setenv("KLOUDVIEW_INTERVAL", value)
		if got := Load().Interval; got <= 0 {
			t.Errorf("KLOUDVIEW_INTERVAL=%q gave %v, which would spin the loop", value, got)
		}
	}
	t.Setenv("KLOUDVIEW_INTERVAL", "30s")
	if got := Load().Interval; got != 30*time.Second {
		t.Errorf("interval = %v, want 30s", got)
	}
}

// The spool is on at 64 MiB unless an operator sizes it, and only an explicit
// 0 turns it off; a value that does not parse keeps the default rather than
// silently disabling it.
func TestSpoolSizeDefaultsOnAndOnlyZeroTurnsItOff(t *testing.T) {
	for _, testCase := range []struct {
		value string
		want  int64
	}{
		{"", 64 << 20},
		{"16", 16 << 20},
		{"0", 0},
		{"-1", 64 << 20},
		{"lots", 64 << 20},
	} {
		t.Setenv("KLOUDVIEW_SPOOL_MAX_MB", testCase.value)
		if got := Load().SpoolMaxBytes; got != testCase.want {
			t.Errorf("KLOUDVIEW_SPOOL_MAX_MB=%q gave %d bytes, want %d", testCase.value, got, testCase.want)
		}
	}
}
