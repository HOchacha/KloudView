package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/access"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

const retiredHost = "node-retired"

// retired is a host in no group whose helper once said it declares the group's
// address, and that nobody has heard from for a day.
func (f *drFixture) retired() {
	f.t.Helper()
	f.memory.UpsertResource(domain.Resource{ID: retiredHost, Name: "r9n01", Type: domain.ResourceNode, AgentID: "agent-retired"})
	f.heardFrom(time.Now().UTC().Add(-24 * time.Hour))
	f.saveDeclaration(domain.ActuatorDeclaration{NodeID: retiredHost, State: domain.ActuatorDeclarationRead, Addresses: []string{drAddress}})
}

func (f *drFixture) heardFrom(at time.Time) {
	f.memory.UpsertAgent(domain.Agent{ID: "agent-retired", NodeID: retiredHost, Hostname: "r9n01",
		Capabilities: []string{"services"}, LastSeenAt: at})
}

// addressMove is a declared failover with its fences settled, at the step that
// adds the address on the recovery side.
func (f *drFixture) addressMove() (domain.RunbookRun, func() string) {
	f.t.Helper()
	run := f.settleFences(f.startedFailover())
	for index, step := range run.Procedure {
		if step.Operation == "vip.add" {
			return run, func() string { return f.server.writeRefused(context.Background(), run, index) }
		}
	}
	f.t.Fatal("this plan moves no address")
	return run, nil
}

func attestGrants() []access.Permission {
	return []access.Permission{{Resource: powerFencingResource, Action: powerFencingAttest}}
}

func TestAQuietHostStillHoldsTheAddressUntilItIsRemoved(t *testing.T) {
	f := newDRFixture(t)
	f.retired()
	_, refused := f.addressMove()
	saysAll(t, "a host silent for a day", refused(), "r9n01", "removes it from KloudView", "two people")

	if got := f.as("admin", http.MethodDelete, "/api/v1/agents/agent-retired", ""); got.Code != http.StatusNoContent {
		t.Fatalf("removing the host = %d %s", got.Code, got.Body.String())
	}
	if refusal := refused(); refusal != "" {
		t.Fatalf("a host somebody removed still blocks the address: %s", refusal)
	}
	// It was not gone after all: its agent enrols again.
	f.retired()
	if refused() == "" {
		t.Fatal("a host that is back in KloudView no longer counts")
	}
}

func TestTwoPeoplesWordInTheRunSettlesAHostThatOnlyDeclaresTheAddress(t *testing.T) {
	f := newDRFixture(t)
	f.retired()
	f.role("role-attest", attestGrants(), drDeclarer, drApprover)
	run, refused := f.addressMove()
	word := func(who string) {
		t.Helper()
		got := f.as(who, http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/fence-attestations",
			`{"nodeId":"`+retiredHost+`","state":"off","method":"pdu","checked":"the rack slot is empty"}`)
		if got.Code != http.StatusCreated {
			t.Fatalf("%s = %d %s", who, got.Code, got.Body.String())
		}
	}
	word(drDeclarer)
	if refused() == "" {
		t.Fatal("one person's word freed the address")
	}
	word(drApprover)
	if refusal := refused(); refusal != "" {
		t.Fatalf("two people said it is off: %s", refusal)
	}
	f.heardFrom(time.Now().UTC().Add(time.Second))
	if refusal := refused(); !strings.Contains(refusal, "r9n01") {
		t.Fatalf("it has reported since they said it was off: %q", refusal)
	}
}

// Two people's word about a host that holds the cluster's primary is not what
// this door is for: that is a second writer, and this run never stopped it.
func TestThatWordDoesNotSettleASecondPrimary(t *testing.T) {
	f := newDRFixture(t)
	f.retired()
	f.role("role-attest", attestGrants(), drDeclarer, drApprover)
	run := f.settleFences(f.startedFailover())
	report := f.standbyReport(nil, true)
	report.Databases[0].Cluster.Role, report.Databases[0].Cluster.Standby = domain.ProtectionRolePrimary, nil
	f.putReportFor(retiredHost, "agent-retired", report)
	for _, who := range []string{drDeclarer, drApprover} {
		f.as(who, http.MethodPost, "/api/v1/runbook-runs/"+run.ID+"/fence-attestations",
			`{"nodeId":"`+retiredHost+`","state":"off","method":"pdu","checked":"the rack slot is empty"}`)
	}
	index := firstWriteStep(t, run)
	if refusal := f.server.writeRefused(context.Background(), run, index); !strings.Contains(refusal, retiredHost) {
		t.Fatalf("%s went ahead: %q", run.Procedure[index].Name, refusal)
	}
}
