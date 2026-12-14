package domain

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// PingProbe is the target a ping rule measures: an IPv4 address the rule's
// writer named, or the node's default gateway. Name labels its readings,
// ping_loss_<name> and ping_rtt_<name>, and means one target fleet-wide.
type PingProbe struct {
	Name    string `json:"name"`
	Address string `json:"address,omitempty"`
	Gateway bool   `json:"gateway,omitempty"`
}

// GatewayProbe is the only name the default gateway is probed under, and
// the gateway is the only target it names.
const GatewayProbe = "gw"

// Ping readings are named by family prefix and target name.
const (
	PingLossPrefix = "ping_loss_"
	PingRTTPrefix  = "ping_rtt_"
)

// Probe limits: targets per node, distinct addresses across the fleet, and
// the round interval the server sends.
const (
	MaxNodePingTargets  = 8
	MaxFleetPingAddrs   = 32
	PingIntervalSeconds = 60
)

var probeName = regexp.MustCompile(`^[a-z][a-z0-9]{0,15}$`)

// PingTargetOf is the target name a ping reading is written against, if it
// is one.
func PingTargetOf(metric string) (string, bool) {
	for _, prefix := range []string{PingLossPrefix, PingRTTPrefix} {
		if name, ok := strings.CutPrefix(metric, prefix); ok {
			return name, true
		}
	}
	return "", false
}

// ProbeAddress parses a target address: an IPv4 literal that is unicast or
// loopback. 0.0.0.0, broadcast and multicast are refused, and so is
// everything that is not a literal, a hostname or a range.
func ProbeAddress(text string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(text)
	if err != nil || !addr.Is4() || addr.String() != text || addr.IsUnspecified() || addr.IsMulticast() || addr == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return netip.Addr{}, false
	}
	return addr, true
}

// ValidatePingProbe checks a metric rule's probe against its metric: a
// ping reading needs a probe of the same name, and nothing else takes one.
func ValidatePingProbe(metric string, probe *PingProbe) error {
	name, isPing := PingTargetOf(metric)
	switch {
	case !isPing && probe == nil:
		return nil
	case !isPing:
		return errors.New("only a ping_loss_ or ping_rtt_ rule takes a probe")
	case probe == nil:
		return fmt.Errorf("%s needs a probe: {\"name\": %q, \"address\": an IPv4 address}, or {\"name\": \"gw\", \"gateway\": true}", metric, name)
	case probe.Name != name:
		return fmt.Errorf("the probe's name must be %q, as in %s", name, metric)
	case !probeName.MatchString(probe.Name):
		return errors.New("a probe name is a lowercase letter and up to 15 lowercase letters or digits")
	case probe.Gateway != (probe.Name == GatewayProbe):
		return errors.New("the default gateway is probed as {\"name\": \"gw\", \"gateway\": true}, and gw names nothing else")
	case probe.Gateway && probe.Address != "":
		return errors.New("a gateway probe takes no address: the agent reads it from the node's default route")
	}
	if _, ok := ProbeAddress(probe.Address); !probe.Gateway && !ok {
		return errors.New("a probe address is one IPv4 address, unicast or loopback, such as 10.0.0.1; hostnames, ranges and IPv6 are not probed")
	}
	return nil
}

// ErrProbeConflict is a rule giving a target name another address than a
// rule already has for it.
var ErrProbeConflict = errors.New("probe conflict")

// CheckProbes refuses a rule set in which one target name means two
// targets, or the fleet probes more than MaxFleetPingAddrs addresses. The
// error names only the written rule's own target: the others may be in
// scopes the writer cannot read.
func CheckProbes(rules []AlertRule, written AlertRule) error {
	addrs := map[string]bool{}
	for _, rule := range rules {
		if rule.Probe == nil {
			continue
		}
		if written.Probe != nil && rule.ID != written.ID && rule.Probe.Name == written.Probe.Name && *rule.Probe != *written.Probe {
			return fmt.Errorf("%w: the probe name %s already stands for another target; choose another name", ErrProbeConflict, written.Probe.Name)
		}
		if rule.Enabled && !rule.Probe.Gateway {
			addrs[rule.Probe.Address] = true
		}
	}
	if len(addrs) > MaxFleetPingAddrs {
		return fmt.Errorf("the fleet would probe more than %d distinct addresses", MaxFleetPingAddrs)
	}
	return nil
}
