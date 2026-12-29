package actuator

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Moving a service address.
//
// The address and the interface are in /etc/kloudview/actions.json. A request
// names a declared entry by name, so there is no path by which a caller -- a
// compromised server, a compromised agent, a procedure somebody wrote -- picks
// which address goes on which interface. It picks between the entries an
// operator already wrote down, and that is all.
//
// What it does, in order: refuse if another host on the segment answers for
// the address, add it, tell the neighbours, and then read the interface back
// and say what is on it. The probe is the important one. Two hosts holding one
// address is the failure this action exists to avoid, and the only thing that
// can see it from here is the network.
//
// After a reboot the address is gone. The actuator writes nothing to
// /etc/netplan, to NetworkManager or to an ifcfg file, and it does not enable
// anything that would put the address back at boot. That is deliberate: a
// server that was fenced must not come back holding the service address. The
// add also reports whether some persistent configuration already names the
// address, because if one does then the reboot promise is that file's and not
// this helper's.

// vipProbeWait is how long the probe listens for another host to answer. RFC
// 5227 uses one second per probe; two covers a segment where the first frame
// is lost and is still inside any step timeout a procedure would set.
const vipProbeWait = 2 * time.Second

// persistentNetworkPaths are where the supported distributions keep network
// configuration that survives a reboot. They are read, never written: the
// answer says whether one of them names the address, so an operator is told
// that the reboot promise is not this helper's to make.
var persistentNetworkPaths = []string{
	"/etc/netplan",
	"/etc/NetworkManager/system-connections",
	"/etc/sysconfig/network-scripts",
	"/etc/network/interfaces",
	"/etc/network/interfaces.d",
	"/etc/systemd/network",
}

// VIPAdd puts one declared address on one declared interface.
func (h *hostOps) VIPAdd(ctx context.Context, vip DeclaredVIP) (map[string]string, error) {
	if h.ip == "" {
		return nil, refuse("this host has no ip command in %v, so no address can be moved", ipCandidates)
	}
	prefix := vip.Prefix()
	if !prefix.IsValid() {
		return nil, refuse("the vip %s names an address this build cannot read", vip.Name)
	}
	facts := map[string]string{"vip": vip.Name, "address": vip.Address, "interface": vip.Interface, "persistent": "false"}

	link, err := h.linkState(ctx, vip.Interface)
	if err != nil {
		return facts, refuse("%v", err)
	}
	facts["linkState"] = link
	if link != "UP" && link != "UNKNOWN" {
		return facts, refuse("the interface %s is %s, so an address on it would answer for nothing", vip.Interface, link)
	}

	held, err := h.addressPresent(ctx, vip.Interface, prefix)
	if err != nil {
		return facts, fmt.Errorf("%v", err)
	}
	if held {
		// Converging rather than failing: the address is where the action says
		// it should be. The announcement goes out anyway, because the reason
		// this is being asked for twice may be that the neighbours did not
		// hear the first time.
		facts["outcome"] = "already-present"
		facts["announced"] = h.announce(vip, facts)
		facts["persistentConfig"] = strings.Join(persistentConfigNaming(prefix.Addr()), ",")
		return facts, nil
	}

	// The one question only the network can answer. A host that holds the
	// address answers the probe, and two hosts holding one address is the
	// failure this action exists to avoid.
	answered, mac, probeErr := h.arp.probe(vip.Interface, prefix.Addr(), vipProbeWait)
	switch {
	case probeErr != nil:
		facts["outcome"] = "not-added"
		facts["probe"] = "unreadable"
		return facts, refuse("whether another host already answers for %s could not be checked, so it was not added: %v", prefix.Addr(), probeErr)
	case answered:
		facts["outcome"] = "not-added"
		facts["probe"] = "answered"
		facts["answeredBy"] = mac
		return facts, refuse("%s is already answered for on %s by %s, so adding it here would put two hosts on one address", prefix.Addr(), vip.Interface, mac)
	}
	facts["probe"] = "no-answer"

	if _, err := h.run(ctx, h.ip, "address", "add", prefix.String(), "dev", vip.Interface); err != nil {
		facts["outcome"] = "not-added"
		return facts, fmt.Errorf("%s could not be added to %s: %v", prefix, vip.Interface, err)
	}
	facts["announced"] = h.announce(vip, facts)

	// Read back, because a command that exited zero is not an address that is
	// on the interface.
	present, err := h.addressPresent(ctx, vip.Interface, prefix)
	if err != nil {
		facts["outcome"] = "added-unproven"
		return facts, fmt.Errorf("%s was added to %s and the interface could not be read back, so nothing proves it is there: %v", prefix, vip.Interface, err)
	}
	if !present {
		facts["outcome"] = "not-added"
		return facts, fmt.Errorf("%s was added to %s and is not on the interface afterwards", prefix, vip.Interface)
	}
	facts["outcome"] = "added"
	facts["persistentConfig"] = strings.Join(persistentConfigNaming(prefix.Addr()), ",")
	if facts["persistentConfig"] != "" {
		facts["persistent"] = "unknown"
	}
	for key, value := range facts {
		if value == "" {
			delete(facts, key)
		}
	}
	return facts, nil
}

// VIPRemove takes one declared address off one declared interface.
func (h *hostOps) VIPRemove(ctx context.Context, vip DeclaredVIP) (map[string]string, error) {
	if h.ip == "" {
		return nil, refuse("this host has no ip command in %v, so no address can be moved", ipCandidates)
	}
	prefix := vip.Prefix()
	if !prefix.IsValid() {
		return nil, refuse("the vip %s names an address this build cannot read", vip.Name)
	}
	facts := map[string]string{"vip": vip.Name, "address": vip.Address, "interface": vip.Interface}

	present, err := h.addressPresent(ctx, vip.Interface, prefix)
	if err != nil {
		return facts, fmt.Errorf("%v", err)
	}
	if !present {
		facts["outcome"] = "already-absent"
		return facts, nil
	}
	if _, err := h.run(ctx, h.ip, "address", "del", prefix.String(), "dev", vip.Interface); err != nil {
		facts["outcome"] = "not-removed"
		return facts, fmt.Errorf("%s could not be removed from %s: %v", prefix, vip.Interface, err)
	}
	still, err := h.addressPresent(ctx, vip.Interface, prefix)
	if err != nil {
		facts["outcome"] = "removed-unproven"
		return facts, fmt.Errorf("%s was removed from %s and the interface could not be read back, so nothing proves it is gone: %v", prefix, vip.Interface, err)
	}
	if still {
		facts["outcome"] = "not-removed"
		return facts, fmt.Errorf("%s is still on %s after the removal", prefix, vip.Interface)
	}
	facts["outcome"] = "removed"
	return facts, nil
}

// announce tells the neighbours the address is here, and says in the facts
// whether it managed to. A failed announcement is not a failed add: the
// address is on the interface and answering, and the neighbours will learn it
// when their caches expire. It is reported so an operator who sees traffic
// still going to the old host knows why.
func (h *hostOps) announce(vip DeclaredVIP, facts map[string]string) string {
	if err := h.arp.announce(vip.Interface, vip.Prefix().Addr()); err != nil {
		facts["announceError"] = clip(err.Error())
		return "false"
	}
	return "true"
}

// ipAddress is the part of `ip -json address show` this code reads.
type ipAddress struct {
	IfName    string `json:"ifname"`
	OperState string `json:"operstate"`
	AddrInfo  []struct {
		Family    string `json:"family"`
		Local     string `json:"local"`
		PrefixLen int    `json:"prefixlen"`
	} `json:"addr_info"`
}

// linkState is the interface's operational state, or the refusal that says
// there is no such interface.
func (h *hostOps) linkState(ctx context.Context, name string) (string, error) {
	entries, err := h.showAddresses(ctx, name)
	if err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return "", fmt.Errorf("there is no interface called %s on this host", name)
	}
	return strings.ToUpper(entries[0].OperState), nil
}

// addressPresent reports whether exactly this address and prefix length are on
// the interface.
func (h *hostOps) addressPresent(ctx context.Context, name string, prefix netip.Prefix) (bool, error) {
	entries, err := h.showAddresses(ctx, name)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		for _, address := range entry.AddrInfo {
			local, err := netip.ParseAddr(address.Local)
			if err != nil {
				continue
			}
			if local == prefix.Addr() && address.PrefixLen == prefix.Bits() {
				return true, nil
			}
		}
	}
	return false, nil
}

func (h *hostOps) showAddresses(ctx context.Context, name string) ([]ipAddress, error) {
	output, err := h.run(ctx, h.ip, "-json", "address", "show", "dev", name)
	if err != nil {
		return nil, fmt.Errorf("the interface %s could not be read: %v", name, err)
	}
	var entries []ipAddress
	if err := json.Unmarshal([]byte(strings.TrimSpace(output)), &entries); err != nil {
		return nil, fmt.Errorf("the interface %s was read and the answer could not be parsed: %v", name, err)
	}
	return entries, nil
}

// persistentConfigNaming is which network configuration files, if any, name
// this address. It is read-only and it is a grep: the point is to tell an
// operator that something other than this helper may put the address back at
// boot, not to understand every format.
func persistentConfigNaming(address netip.Addr) []string {
	text := address.String()
	found := []string{}
	for _, root := range persistentNetworkPaths {
		info, err := os.Stat(root)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			if fileNames(root, text) {
				found = append(found, root)
			}
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			path := filepath.Join(root, entry.Name())
			if fileNames(path, text) {
				found = append(found, path)
			}
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

// fileNames reports whether a configuration file mentions the address. Bounded
// at 1 MiB: anything larger is not a network configuration file.
func fileNames(path, address string) bool {
	info, err := os.Stat(path)
	if err != nil || info.Size() > 1<<20 {
		return false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.Contains(string(raw), address)
}
