package api

import "net/http"

// What the KloudView server itself can do on a disaster day, when the host does
// not answer and its own actuator cannot help: cut the power through the
// management controller, record a person's word that a server is dead, move
// traffic, check the service from outside, and say who may declare.
//
// Each of those registers its own routes in its own file, and this is the one
// place that names them, so the order a reader meets them in is the order a
// recovery uses them in. It is empty while each part is still being written;
// a part that is not registered here is a part the API does not serve.
func (s *Server) registerDRSwitchRoutes(mux *http.ServeMux) {
	s.registerPowerFencingRoutes(mux)
	s.registerFenceAttestationRoutes(mux)
	s.registerDeclarerAuthorityRoutes(mux)
}
