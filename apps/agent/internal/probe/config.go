package probe

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"

	"github.com/kloudview/kloudview/apps/agent/internal/inventory"
)

// Config is the server's collection config: the kernel parameters to read
// and the targets to ping. It holds only data, and the agent takes it whole
// or not at all.
type Config struct {
	Schema  int          `json:"schema"`
	Version string       `json:"version"`
	Sysctl  SysctlConfig `json:"sysctl"`
	Ping    *PingConfig  `json:"ping,omitempty"`
}

// PingConfig is schema 2's ping: targets probed every IntervalSeconds.
type PingConfig struct {
	IntervalSeconds int      `json:"intervalSeconds"`
	Targets         []Target `json:"targets"`
}

// Target is one address to probe, or with Gateway the node's default
// gateway, named gw. Name labels its readings.
type Target struct {
	Name    string `json:"name"`
	Address string `json:"address,omitempty"`
	Gateway bool   `json:"gateway,omitempty"`
}

type SysctlConfig struct {
	Keys []string `json:"keys"`
}

// Schema is the newest document shape this agent reads. It reports it in
// its inventory, and the server sends nothing newer. Schema 2 added ping.
const Schema = 2

// MaxConfigBytes and MaxSysctlKeys are the most the agent takes, whatever
// the server sends: a server or a man in the middle that sends more gets the
// whole document refused.
const (
	MaxConfigBytes = 24 << 10
	MaxSysctlKeys  = 128
	MaxTargets     = 8
)

// The round interval is held between these, whatever the server sends.
const (
	minInterval = 30
	maxInterval = 600
)

var configVersion = regexp.MustCompile(`^[0-9a-f]{16}$`)

// DecodeConfig parses the document a heartbeat carried. A field this agent
// does not know, a document over MaxConfigBytes, or any value out of bounds
// refuses all of it. The error names no key: the node's inventory, where it
// is reported, is readable by people who cannot read every rule.
func DecodeConfig(raw []byte) (Config, error) {
	if len(raw) > MaxConfigBytes {
		return Config{}, fmt.Errorf("config is %d bytes, over %d", len(raw), MaxConfigBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var config Config
	if err := decoder.Decode(&config); err != nil {
		return Config{}, fmt.Errorf("config is not a document this agent reads: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("config is followed by more data")
	}
	switch {
	case config.Schema < 1 || config.Schema > Schema:
		return Config{}, fmt.Errorf("config schema %d is not one this agent reads (1 to %d)", config.Schema, Schema)
	case !configVersion.MatchString(config.Version):
		return Config{}, errors.New("config version is not 16 hex digits")
	case len(config.Sysctl.Keys) > MaxSysctlKeys:
		return Config{}, fmt.Errorf("config names %d kernel parameters, over %d", len(config.Sysctl.Keys), MaxSysctlKeys)
	}
	for _, key := range config.Sysctl.Keys {
		if !inventory.SysctlKeyAllowed(key) {
			return Config{}, errors.New("config names a kernel parameter this agent does not read")
		}
	}
	if config.Ping == nil {
		return config, nil
	}
	if config.Schema < 2 {
		return Config{}, errors.New("config carries ping in a schema without it")
	}
	if len(config.Ping.Targets) > MaxTargets {
		return Config{}, fmt.Errorf("config names %d ping targets, over %d", len(config.Ping.Targets), MaxTargets)
	}
	names := map[string]bool{}
	for _, target := range config.Ping.Targets {
		if err := checkTarget(target); err != nil || names[target.Name] {
			return Config{}, errors.New("config names a ping target this agent does not probe")
		}
		names[target.Name] = true
	}
	config.Ping.IntervalSeconds = min(max(config.Ping.IntervalSeconds, minInterval), maxInterval)
	return config, nil
}

// checkTarget holds a target to what the server allows: the gateway only as
// gw, and otherwise one IPv4 literal, unicast or loopback.
func checkTarget(target Target) error {
	if !ValidTargetName(target.Name) || target.Gateway != (target.Name == "gw") {
		return errors.New("bad name")
	}
	if target.Gateway {
		if target.Address != "" {
			return errors.New("gateway with an address")
		}
		return nil
	}
	if _, ok := targetAddress(target.Address); !ok {
		return errors.New("bad address")
	}
	return nil
}

func targetAddress(text string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(text)
	if err != nil || !addr.Is4() || addr.String() != text || addr.IsUnspecified() || addr.IsMulticast() || addr == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return netip.Addr{}, false
	}
	return addr, true
}

// Applied is the config the agent runs on and the reason it refused the
// last one, if it did. A refused document leaves the previous config in
// place. It lives in memory only: after a restart the agent collects
// nothing extra until its first heartbeat.
type Applied struct {
	Config Config
	Error  string
}

// Apply takes a document the server sent, and says whether what the agent
// reports changed, so the inventory goes out now rather than in five
// minutes. The same refusal again is no change.
func (a *Applied) Apply(raw []byte) bool {
	config, err := DecodeConfig(raw)
	if err != nil {
		changed := a.Error != err.Error()
		a.Error = err.Error()
		return changed
	}
	changed := a.Error != "" || a.Config.Version != config.Version
	a.Config, a.Error = config, ""
	return changed
}

// Report is the inventory's probes section.
func (a *Applied) Report() *inventory.Probes {
	return &inventory.Probes{ConfigSchema: Schema, ConfigVersion: a.Config.Version, ConfigError: a.Error}
}
