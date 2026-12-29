package api

import (
	"net/http"
	"sort"
	"strings"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// How many guests the fleet-wide list carries; a node asked for by id lists
// all of its own.
const networkTopGuests = 20

type networkFlow struct {
	Rx float64 `json:"rx"`
	Tx float64 `json:"tx"`
}

func (f networkFlow) total() float64 { return f.Rx + f.Tx }

func (f *networkFlow) add(other networkFlow) {
	f.Rx += other.Rx
	f.Tx += other.Tx
}

type networkUplink struct {
	Name string `json:"name"`
	networkFlow
	// Speed is what the NIC negotiated, in bytes per second, and Utilisation
	// the busier direction's share of it, as a percent. Both are absent when
	// the agent sent neither: an agent too old to read them, a NIC with no
	// carrier, or a driver that does not know its speed. Absent is not zero,
	// and a caller that shows 0% for an unknown link is claiming headroom it
	// cannot see.
	Speed       *float64 `json:"speed,omitempty"`
	Utilisation *float64 `json:"utilisation,omitempty"`
}

type networkGuest struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	HostID string `json:"hostId"`
	networkFlow
}

type networkNode struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	GroupIDs []string `json:"groupIds"`
	networkFlow
	Uplinks []networkUplink `json:"uplinks"`
	// PeakUtilisation is the busiest NIC's share of its own link, which is the
	// closest this host is to filling a switch port. Absent while no NIC of
	// its own reported one.
	PeakUtilisation *float64 `json:"peakUtilisation,omitempty"`
	// Guests is what this host's VMs and containers move together.
	Guests     networkFlow `json:"guests"`
	GuestCount int         `json:"guestCount"`
	// HostOwn is the uplink traffic no guest accounts for: the host itself.
	HostOwn networkFlow `json:"hostOwn"`
	// Local is guest traffic that never reached an uplink: at least this
	// much went between guests on the same host.
	Local networkFlow `json:"local"`
}

type networkGroup struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Nodes int    `json:"nodes"`
	networkFlow
}

// networkBreakdown answers where network load is, one level at a time:
// groups by the sum of their hosts, hosts by their uplinks, each host's NICs,
// and the guests on it. A host's number is the traffic that left or reached
// the machine; its guests' traffic is inside it, not added to it.
func (s *Server) networkBreakdown(w http.ResponseWriter, r *http.Request) {
	focus := r.URL.Query().Get("nodeId")
	rates := s.store.NetworkRates()
	latest := s.store.LatestMetrics()
	allowed := s.resourceAuthorizer(r, "resources", "read")
	resources := map[string]domain.Resource{}
	for _, resource := range s.store.ListLiveResources() {
		if allowed(resource.ID) {
			resources[resource.ID] = resource
		}
	}
	flow := func(id string) networkFlow {
		rate := rates[id]
		return networkFlow{Rx: rate.Rx, Tx: rate.Tx}
	}

	guestsByHost := map[string][]networkGuest{}
	for _, relation := range s.store.ListRelations() {
		if relation.Type != "hosts" && relation.Type != "runs" {
			continue
		}
		host, hostOK := resources[relation.SourceID]
		guest, guestOK := resources[relation.TargetID]
		if !hostOK || !guestOK || !isHost(host.Type) || guest.Type != domain.ResourceVM && guest.Type != domain.ResourceContainer {
			continue
		}
		guestsByHost[host.ID] = append(guestsByHost[host.ID], networkGuest{
			ID: guest.ID, Name: guest.Name, Type: string(guest.Type), HostID: host.ID, networkFlow: flow(guest.ID),
		})
	}

	groupIndex := map[string]*networkGroup{}
	for _, group := range s.store.ListGroups() {
		if s.authorizeGroupTarget(r, "resources", "read", group.ID) {
			groupIndex[group.ID] = &networkGroup{ID: group.ID, Name: group.Name, Type: group.Type}
		}
	}

	nodes := []networkNode{}
	topGuests := []networkGuest{}
	var focusGuests []networkGuest
	for _, resource := range resources {
		if !isHost(resource.Type) {
			continue
		}
		node := networkNode{ID: resource.ID, Name: resource.Name, Type: string(resource.Type), networkFlow: flow(resource.ID), Uplinks: uplinksOf(latest[resource.ID].Values), GroupIDs: []string{}}
		node.PeakUtilisation = peakUtilisation(node.Uplinks)
		guests := guestsByHost[resource.ID]
		for _, guest := range guests {
			node.Guests.add(guest.networkFlow)
		}
		node.GuestCount = len(guests)
		node.HostOwn = networkFlow{Rx: max(0, node.Rx-node.Guests.Rx), Tx: max(0, node.Tx-node.Guests.Tx)}
		node.Local = networkFlow{Rx: max(0, node.Guests.Rx-node.Rx), Tx: max(0, node.Guests.Tx-node.Tx)}
		// A group sums throughput and nothing else. Its hosts' NICs are on
		// different switch ports, each with its own link, so there is no
		// capacity to divide the sum by: averaging the ports' utilisation
		// would hide one saturated uplink behind nine idle ones, and adding
		// their speeds would describe a link nothing in the rack has. Peak
		// utilisation stays per host, where a port is a real thing.
		for _, groupID := range s.store.ResourceGroupIDs(resource.ID) {
			if group := groupIndex[groupID]; group != nil {
				group.Nodes++
				group.add(node.networkFlow)
				node.GroupIDs = append(node.GroupIDs, groupID)
			}
		}
		nodes = append(nodes, node)
		topGuests = append(topGuests, guests...)
		if resource.ID == focus {
			focusGuests = append([]networkGuest{}, guests...)
		}
	}

	sort.Slice(nodes, func(i, j int) bool {
		return busier(nodes[i].networkFlow, nodes[j].networkFlow, nodes[i].Name, nodes[j].Name)
	})
	sortGuests(topGuests)
	if len(topGuests) > networkTopGuests {
		topGuests = topGuests[:networkTopGuests]
	}
	groups := make([]networkGroup, 0, len(groupIndex))
	for _, group := range groupIndex {
		if group.Nodes > 0 {
			groups = append(groups, *group)
		}
	}
	sort.Slice(groups, func(i, j int) bool {
		return busier(groups[i].networkFlow, groups[j].networkFlow, groups[i].Name, groups[j].Name)
	})

	response := map[string]any{"groups": groups, "nodes": nodes, "topGuests": topGuests}
	if focus != "" {
		if _, ok := resources[focus]; !ok {
			writeError(w, http.StatusNotFound, "resource_not_found", "node is not visible")
			return
		}
		sortGuests(focusGuests)
		response["guests"] = focusGuests
	}
	writeJSON(w, http.StatusOK, response)
}

// peakUtilisation is the busiest NIC's share of its own link. NICs that
// reported no utilisation are left out rather than counted as idle, and a host
// where none did has no peak at all.
func peakUtilisation(uplinks []networkUplink) *float64 {
	var peak *float64
	for _, uplink := range uplinks {
		if uplink.Utilisation != nil && (peak == nil || *uplink.Utilisation > *peak) {
			peak = uplink.Utilisation
		}
	}
	return peak
}

func isHost(kind domain.ResourceType) bool {
	return kind == domain.ResourceNode || kind == domain.ResourceHypervisor
}

func busier(a, b networkFlow, nameA, nameB string) bool {
	if a.total() != b.total() {
		return a.total() > b.total()
	}
	return nameA < nameB
}

func sortGuests(guests []networkGuest) {
	sort.Slice(guests, func(i, j int) bool {
		return busier(guests[i].networkFlow, guests[j].networkFlow, guests[i].Name, guests[j].Name)
	})
}

// uplinksOf reads the per-NIC readings an agent sends with a node's sample,
// busiest first: the rates net_rx_<nic> and net_tx_<nic>, and where the agent
// could read the link, its speed link_speed_<nic> and the share of it in use
// net_util_<nic>.
//
// A NIC is in the list because it reported throughput. A speed on its own,
// which only the sample's value cap can leave behind, is dropped rather than
// listed as a NIC moving 0 bytes.
func uplinksOf(values map[string]float64) []networkUplink {
	byName := map[string]*networkUplink{}
	for name, value := range values {
		direction, nic, ok := strings.Cut(strings.TrimPrefix(name, "net_"), "_")
		if !ok || !strings.HasPrefix(name, "net_") || direction != "rx" && direction != "tx" || nic == "" {
			continue
		}
		uplink := byName[nic]
		if uplink == nil {
			uplink = &networkUplink{Name: nic}
			byName[nic] = uplink
		}
		if direction == "rx" {
			uplink.Rx = value
		} else {
			uplink.Tx = value
		}
	}
	for name, value := range values {
		if nic, ok := strings.CutPrefix(name, "link_speed_"); ok {
			if uplink := byName[nic]; uplink != nil {
				uplink.Speed = &value
			}
		}
		if nic, ok := strings.CutPrefix(name, "net_util_"); ok {
			if uplink := byName[nic]; uplink != nil {
				uplink.Utilisation = &value
			}
		}
	}
	items := make([]networkUplink, 0, len(byName))
	for _, uplink := range byName {
		items = append(items, *uplink)
	}
	sort.Slice(items, func(i, j int) bool {
		return busier(items[i].networkFlow, items[j].networkFlow, items[i].Name, items[j].Name)
	})
	return items
}
