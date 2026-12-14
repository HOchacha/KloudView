package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
)

// AgentConfig is what one node's agent is told to collect beyond its own
// readings: the kernel parameters its sysctl rules name. It is derived from
// the enabled rules whose scope holds the node, and from nothing else, so it
// changes only with a rule or with the node's scope. The agent decodes it
// strictly and refuses the whole document on anything it does not know.
type AgentConfig struct {
	Schema  int          `json:"schema"`
	Version string       `json:"version"`
	Sysctl  SysctlConfig `json:"sysctl"`
}

type SysctlConfig struct {
	Keys []string `json:"keys"`
}

// AgentConfigSchema is the newest document shape the server renders. An
// agent states the newest it reads, and gets the older of the two.
const AgentConfigSchema = 1

// MaxAgentConfigBytes is the largest document the agent accepts. 128 keys of
// 128 bytes, the most a node can be given, render to about 17 KiB.
const MaxAgentConfigBytes = 24 << 10

// MaxNodeSysctlKeys is how many kernel parameters one node may be asked
// for, across every rule that applies to it.
const MaxNodeSysctlKeys = 128

// BuildAgentConfig is the document for a node in a schema: the union of
// what the given rules, those that apply to the node, ask of its agent.
// Version is a hash of the rest, so an unchanged document keeps its version.
func BuildAgentConfig(schema int, rules []AlertRule) AgentConfig {
	config := AgentConfig{Schema: min(schema, AgentConfigSchema), Sysctl: SysctlConfig{Keys: []string{}}}
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		for _, target := range rule.Sysctls {
			config.Sysctl.Keys = append(config.Sysctl.Keys, target.Key)
		}
	}
	slices.Sort(config.Sysctl.Keys)
	config.Sysctl.Keys = slices.Compact(config.Sysctl.Keys)
	body, _ := json.Marshal(config)
	sum := sha256.Sum256(body)
	config.Version = hex.EncodeToString(sum[:8])
	return config
}

// CheckAgentConfig says why a node's document exceeds what an agent takes.
// The message names no key, target or rule: the node's rules may be in
// scopes the writer cannot read.
func CheckAgentConfig(config AgentConfig) error {
	if len(config.Sysctl.Keys) > MaxNodeSysctlKeys {
		return fmt.Errorf("a node would be asked for more than %d kernel parameters across its rules", MaxNodeSysctlKeys)
	}
	return nil
}
