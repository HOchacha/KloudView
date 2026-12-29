package api

import (
	"net/http"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// What the KloudView server itself can do on a disaster day, when the host does
// not answer and its own actuator cannot help: cut the power through the
// management controller, record a person's word that a server is dead, move
// traffic, check the service from outside, and say who may declare.
//
// Every one of those routes is written here rather than beside its handlers,
// and for a reason worth knowing: the tool that generates docs/openapi.json
// reads the routes_*.go files and nothing else, so a route registered anywhere
// else serves traffic while being absent from the published API, and the
// openapi check stays green because it never saw it. One file also means the
// order a reader meets these in is the order a recovery uses them in.
func (s *Server) registerDRSwitchRoutes(mux *http.ServeMux) {
	// The management controller a node's power is cut through. Changing one is
	// the same grant that guards who may declare a disaster, because somebody
	// who can repoint a controller can decide which server gets switched off.
	mux.Handle("GET /api/v1/power-controllers", s.require(powerFencingResource, powerFencingRead, http.HandlerFunc(s.listPowerControllers)))
	mux.Handle("GET /api/v1/power-controllers/{nodeId}", s.require(powerFencingResource, powerFencingRead, http.HandlerFunc(s.getPowerController)))
	mux.Handle("PUT /api/v1/power-controllers/{nodeId}", s.require(protectionGroupResource, domain.DeclareAuthority, http.HandlerFunc(s.putPowerController)))
	mux.Handle("DELETE /api/v1/power-controllers/{nodeId}", s.require(protectionGroupResource, domain.DeclareAuthority, http.HandlerFunc(s.deletePowerController)))
	// A check reads the power state and changes nothing, so it needs only the
	// grant to read, and is marked as the read it is.
	mux.Handle("POST /api/v1/power-controllers/{nodeId}/check", readOnly(s.require(powerFencingResource, powerFencingRead, http.HandlerFunc(s.checkPowerController)).ServeHTTP))
	mux.Handle("POST /api/v1/power-controllers/{nodeId}/fence", s.require(powerFencingResource, powerFencingFence, http.HandlerFunc(s.fencePowerController)))
	mux.Handle("POST /api/v1/power-controllers/{nodeId}/power-on", s.require(powerFencingResource, powerFencingPowerOn, http.HandlerFunc(s.powerOnController)))
	mux.Handle("GET /api/v1/power-controllers/{nodeId}/attempts", s.require(powerFencingResource, powerFencingRead, http.HandlerFunc(s.listFenceAttempts)))

	// Two people's word that a server is off, when its power could not be cut
	// or cutting it proved nothing.
	mux.Handle("POST /api/v1/runbook-runs/{id}/fence-attestations", s.require(powerFencingResource, powerFencingAttest, http.HandlerFunc(s.addFenceAttestation)))
	mux.Handle("GET /api/v1/runbook-runs/{id}/fence-attestations", s.require(powerFencingResource, powerFencingRead, http.HandlerFunc(s.readFenceAttestations)))

	// Who may declare a disaster for a group, and where each of them stands
	// right now.
	mux.Handle("GET /api/v1/protection-groups/{id}/declarers", s.require(protectionGroupResource, "read", http.HandlerFunc(s.listGroupDeclarers)))

	// Moving a group's traffic off the failed site, by webhook and by DNS, and
	// looking from outside to see whether it moved.
	mux.Handle("GET /api/v1/protection-groups/{id}/traffic-switch",
		s.require("protection-groups", "read", http.HandlerFunc(s.getTrafficSwitch)))
	mux.Handle("PUT /api/v1/protection-groups/{id}/traffic-switch",
		s.require("protection-groups", trafficAuthorityAction, http.HandlerFunc(s.putTrafficSwitch)))
	mux.Handle("DELETE /api/v1/protection-groups/{id}/traffic-switch",
		s.require("protection-groups", trafficAuthorityAction, http.HandlerFunc(s.deleteTrafficSwitch)))
	mux.Handle("POST /api/v1/protection-groups/{id}/traffic-switch/switch",
		s.require("protection-groups", trafficSwitchAction, http.HandlerFunc(s.switchTraffic)))
	mux.Handle("POST /api/v1/protection-groups/{id}/traffic-switch/observe",
		s.require("protection-groups", trafficSwitchAction, http.HandlerFunc(s.observeTrafficSwitch)))

	// Proving from outside a node that its service answers, which is what a
	// listening socket reported by the node's own agent never was.
	mux.Handle("GET /api/v1/service-checks", s.require("protection-groups", "read", http.HandlerFunc(s.listServiceChecks)))
	mux.Handle("POST /api/v1/service-checks", s.require("protection-groups", "update", http.HandlerFunc(s.createServiceCheck)))
	mux.Handle("PUT /api/v1/service-checks/{id}", s.require("protection-groups", "update", http.HandlerFunc(s.updateServiceCheck)))
	mux.Handle("DELETE /api/v1/service-checks/{id}", s.require("protection-groups", "update", http.HandlerFunc(s.deleteServiceCheck)))
	mux.Handle("POST /api/v1/service-checks/{id}/run", s.require("protection-groups", "read", http.HandlerFunc(s.runServiceCheck)))
}
