// Package probe holds what the server asks this agent to collect for its
// rules, beyond the agent's own readings.
package probe

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/kloudview/kloudview/apps/agent/internal/inventory"
)

// Config is the server's collection config: the kernel parameters to read.
// It holds only data, and the agent takes it whole or not at all.
type Config struct {
	Schema  int          `json:"schema"`
	Version string       `json:"version"`
	Sysctl  SysctlConfig `json:"sysctl"`
}

type SysctlConfig struct {
	Keys []string `json:"keys"`
}

// Schema is the newest document shape this agent reads. It reports it in
// its inventory, and the server sends nothing newer.
const Schema = 1

// MaxConfigBytes and MaxSysctlKeys are the most the agent takes, whatever
// the server sends: a server or a man in the middle that sends more gets the
// whole document refused.
const (
	MaxConfigBytes = 24 << 10
	MaxSysctlKeys  = 128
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
	return config, nil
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
