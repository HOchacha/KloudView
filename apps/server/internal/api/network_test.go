package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// Two counter samples ten seconds apart give a resource a rate of
// rx/10 and tx/10 bytes per second.
func seedRate(memory *store.Memory, id string, rx, tx uint64, values map[string]float64) {
	start := time.Now().UTC().Add(-time.Minute)
	memory.AddMetric(domain.MetricSample{ResourceID: id, Timestamp: start})
	memory.AddMetric(domain.MetricSample{ResourceID: id, Timestamp: start.Add(10 * time.Second), NetworkRx: rx, NetworkTx: tx, Values: values})
}

type breakdownBody struct {
	Groups []networkGroup `json:"groups"`
	Nodes  []networkNode  `json:"nodes"`
	Top    []networkGuest `json:"topGuests"`
	Guests []networkGuest `json:"guests"`
}

func TestNetworkBreakdownLocatesTheLoadLevelByLevel(t *testing.T) {
	memory := store.NewMemory()
	for _, resource := range []domain.Resource{
		{ID: "hv-1", Name: "hv-1", Type: domain.ResourceHypervisor},
		{ID: "node-2", Name: "node-2", Type: domain.ResourceNode},
		{ID: "vm-a", Name: "vm-a", Type: domain.ResourceVM},
		{ID: "vm-b", Name: "vm-b", Type: domain.ResourceVM},
		{ID: "ct-1", Name: "ct-1", Type: domain.ResourceContainer},
	} {
		memory.UpsertResource(resource)
	}
	memory.PutRelation(domain.Relation{ID: "r1", SourceID: "hv-1", TargetID: "vm-a", Type: "hosts"})
	memory.PutRelation(domain.Relation{ID: "r2", SourceID: "hv-1", TargetID: "vm-b", Type: "hosts"})
	memory.PutRelation(domain.Relation{ID: "r3", SourceID: "node-2", TargetID: "ct-1", Type: "runs"})
	memory.PutGroup(domain.Group{ID: "rack-a", Name: "Rack A", Type: "rack"})
	memory.PutMembership(domain.GroupMembership{ID: "m1", GroupID: "rack-a", ResourceID: "hv-1"})
	memory.PutMembership(domain.GroupMembership{ID: "m2", GroupID: "rack-a", ResourceID: "node-2"})

	// hv-1 moves 1000/400 B/s on its uplinks, split over two NICs. Its VMs
	// move 700/300 out of that and 500/0 between themselves.
	seedRate(memory, "hv-1", 10000, 4000, map[string]float64{"net_rx_eno1": 900, "net_tx_eno1": 300, "net_rx_eno2": 100, "net_tx_eno2": 100})
	seedRate(memory, "vm-a", 9000, 3000, nil)
	seedRate(memory, "vm-b", 3000, 0, nil)
	seedRate(memory, "node-2", 500, 500, nil)
	seedRate(memory, "ct-1", 200, 100, nil)

	handler := New(memory, "test-token", "").Handler()
	var body breakdownBody
	if err := json.Unmarshal([]byte(getBody(t, handler, "/api/v1/network?nodeId=hv-1")), &body); err != nil {
		t.Fatal(err)
	}

	if len(body.Groups) != 1 || body.Groups[0].Rx != 1050 || body.Groups[0].Tx != 450 || body.Groups[0].Nodes != 2 {
		t.Fatalf("groups = %+v, want Rack A as its two hosts' 1050/450", body.Groups)
	}
	if len(body.Nodes) != 2 || body.Nodes[0].ID != "hv-1" {
		t.Fatalf("nodes = %+v, want hv-1 first", body.Nodes)
	}
	hv := body.Nodes[0]
	if hv.Rx != 1000 || hv.Tx != 400 {
		t.Fatalf("hv-1 = %v/%v, want its uplinks' 1000/400", hv.Rx, hv.Tx)
	}
	if len(hv.Uplinks) != 2 || hv.Uplinks[0].Name != "eno1" || hv.Uplinks[0].Rx != 900 {
		t.Fatalf("uplinks = %+v, want eno1 first at 900", hv.Uplinks)
	}
	if hv.GuestCount != 2 || hv.Guests.Rx != 1200 || hv.Guests.Tx != 300 {
		t.Fatalf("guests = %d %+v, want two VMs at 1200/300", hv.GuestCount, hv.Guests)
	}
	// 100 B/s of tx leaves the uplinks that no guest sent: the host itself.
	if hv.HostOwn.Rx != 0 || hv.HostOwn.Tx != 100 {
		t.Fatalf("host itself = %+v, want 0/100", hv.HostOwn)
	}
	// The guests received 200 B/s more than the uplinks did: guest to guest.
	if hv.Local.Rx != 200 || hv.Local.Tx != 0 {
		t.Fatalf("local = %+v, want 200/0", hv.Local)
	}
	if len(body.Guests) != 2 || body.Guests[0].ID != "vm-a" {
		t.Fatalf("hv-1 guests = %+v, want vm-a then vm-b", body.Guests)
	}
	if len(body.Top) != 3 || body.Top[0].ID != "vm-a" || body.Top[2].ID != "ct-1" {
		t.Fatalf("top guests = %+v", body.Top)
	}
}

func TestUplinksOfIgnoresOtherReadings(t *testing.T) {
	uplinks := uplinksOf(map[string]float64{"net_rx_eno1": 5, "net_tx_eno1": 7, "oom_kills": 1, "net_bogus": 3, "netrx_x": 1})
	if len(uplinks) != 1 || uplinks[0].Name != "eno1" || uplinks[0].Rx != 5 || uplinks[0].Tx != 7 {
		t.Fatalf("uplinks = %+v", uplinks)
	}
}
