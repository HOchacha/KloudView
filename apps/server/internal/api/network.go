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
		guests := guestsByHost[resource.ID]
		for _, guest := range guests {
			node.Guests.add(guest.networkFlow)
		}
		node.GuestCount = len(guests)
		node.HostOwn = networkFlow{Rx: max(0, node.Rx-node.Guests.Rx), Tx: max(0, node.Tx-node.Guests.Tx)}
		node.Local = networkFlow{Rx: max(0, node.Guests.Rx-node.Rx), Tx: max(0, node.Guests.Tx-node.Tx)}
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

// uplinksOf reads the per-NIC rates an agent sends with a node's sample,
// net_rx_<nic> and net_tx_<nic>, busiest first.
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
	items := make([]networkUplink, 0, len(byName))
	for _, uplink := range byName {
		items = append(items, *uplink)
	}
	sort.Slice(items, func(i, j int) bool {
		return busier(items[i].networkFlow, items[j].networkFlow, items[i].Name, items[j].Name)
	})
	return items
}
