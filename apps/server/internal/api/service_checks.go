package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// What a person may write down about how a service can be proved to answer,
// and who may write it. The reading itself is in service_check_run.go.
//
// Permissions follow the protection-group code, because a check is a statement
// about one node's service exactly as a membership is:
//
//   - writing one needs protection-groups:update and the grant for the node,
//     because the address it names is the address this server will dial.
//   - reading one, and taking a reading, needs protection-groups:read and the
//     grant for the node. A reader can only ask this server to dial an address
//     somebody with update already wrote down, so the question "may I make this
//     server open a connection" was answered when the check was declared. What
//     stops a reader turning it into load is the bound on how many readings run
//     at once, not a permission.

func (s *Server) registerServiceCheckRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/service-checks", s.require("protection-groups", "read", http.HandlerFunc(s.listServiceChecks)))
	mux.Handle("POST /api/v1/service-checks", s.require("protection-groups", "update", http.HandlerFunc(s.createServiceCheck)))
	mux.Handle("PUT /api/v1/service-checks/{id}", s.require("protection-groups", "update", http.HandlerFunc(s.updateServiceCheck)))
	mux.Handle("DELETE /api/v1/service-checks/{id}", s.require("protection-groups", "update", http.HandlerFunc(s.deleteServiceCheck)))
	mux.Handle("POST /api/v1/service-checks/{id}/run", s.require("protection-groups", "read", http.HandlerFunc(s.runServiceCheck)))
}

// serviceCheckBody is a check as the API reads and writes it: the record, and
// what this server can say about the credentials it names without reading one
// out. Credential never holds anything from the file -- only the reference and
// whether this server can read it, which is the whole of what the operator
// needs to fix one.
type serviceCheckBody struct {
	domain.ServiceCheck
	// Credentials is the state of every credential this check refers to, in
	// the order it refers to them.
	Credentials []credentialState `json:"credentials,omitempty"`
	// GroupID is the protection group this check's service belongs to, empty
	// for a service in none. It is derived on every read and never stored: a
	// check belongs to the service, and the group is where the service
	// currently is.
	GroupID string `json:"groupId,omitempty"`
}

// checkBody reads a check back with what can be said about its credentials.
func (s *Server) checkBody(check domain.ServiceCheck, groups map[string]string) serviceCheckBody {
	body := serviceCheckBody{ServiceCheck: check}
	for _, ref := range credentialRefsOf(check) {
		body.Credentials = append(body.Credentials, s.credentials.describe(ref))
	}
	body.GroupID = groups[domain.ProtectionMemberKey(check.NodeID, check.Service)]
	return body
}

// credentialRefsOf is every credential one check names, in a fixed order.
func credentialRefsOf(check domain.ServiceCheck) []string {
	refs := []string{}
	add := func(ref string) {
		if ref != "" && !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	if check.HTTP != nil {
		add(check.HTTP.Trust.CARef)
	}
	if check.Database != nil {
		add(check.Database.CredentialRef)
		add(check.Database.ClientCertificateRef)
		add(check.Database.Trust.CARef)
	}
	return refs
}

// listServiceChecks answers for one service, one group, or the whole fleet,
// with the nodes this reader may see.
func (s *Server) listServiceChecks(w http.ResponseWriter, r *http.Request) {
	visible := s.resourceAuthorizer(r, "protection-groups", "read")
	groups := s.store.ServiceProtectionGroups()
	nodeID, service := r.URL.Query().Get("nodeId"), r.URL.Query().Get("service")
	groupID := r.URL.Query().Get("groupId")
	items := []serviceCheckBody{}
	for _, check := range s.store.ServiceChecks() {
		if !visible(check.NodeID) {
			continue
		}
		if nodeID != "" && check.NodeID != nodeID {
			continue
		}
		if service != "" && check.Service != service {
			continue
		}
		if groupID != "" && groups[domain.ProtectionMemberKey(check.NodeID, check.Service)] != groupID {
			continue
		}
		items = append(items, s.checkBody(check, groups))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) createServiceCheck(w http.ResponseWriter, r *http.Request) {
	var body serviceCheckBody
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	body.ID = fmt.Sprintf("sc-%d", time.Now().UnixNano())
	if !s.checkWriteAllowed(w, r, body.ServiceCheck) {
		return
	}
	if code, err := s.validateServiceCheck(r, &body.ServiceCheck, nil); err != nil {
		writeError(w, http.StatusBadRequest, code, err.Error())
		return
	}
	stored := s.store.PutServiceCheck(body.ServiceCheck)
	s.recordServiceCheck(r, stored, nil, "created")
	writeJSON(w, http.StatusCreated, s.checkBody(stored, s.store.ServiceProtectionGroups()))
}

func (s *Server) updateServiceCheck(w http.ResponseWriter, r *http.Request) {
	current, ok := s.store.ServiceCheck(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "service check not found")
		return
	}
	var body serviceCheckBody
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	body.ID = current.ID
	// Both the check as it is and as it would be: moving a check to another
	// node needs the grant for both, or a writer scoped to one node could
	// point another node's check wherever they liked.
	if !s.checkWriteAllowed(w, r, current) || !s.checkWriteAllowed(w, r, body.ServiceCheck) {
		return
	}
	if code, err := s.validateServiceCheck(r, &body.ServiceCheck, &current); err != nil {
		writeError(w, http.StatusBadRequest, code, err.Error())
		return
	}
	// The version the author had on screen, as a group edit uses. Without one
	// only a change during this request is caught.
	read := current.UpdatedAt
	if !body.UpdatedAt.IsZero() {
		read = body.UpdatedAt
	}
	updated, err := s.store.UpdateServiceCheck(body.ServiceCheck, read)
	if err != nil {
		if errors.Is(err, store.ErrChanged) {
			writeError(w, http.StatusConflict, "service_check_changed", "this check changed since it was read; read it again and retry")
			return
		}
		writeError(w, http.StatusNotFound, "not_found", "service check not found")
		return
	}
	s.recordServiceCheck(r, updated, &current, "updated")
	writeJSON(w, http.StatusOK, s.checkBody(updated, s.store.ServiceProtectionGroups()))
}

func (s *Server) deleteServiceCheck(w http.ResponseWriter, r *http.Request) {
	current, ok := s.store.ServiceCheck(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "service check not found")
		return
	}
	if !s.checkWriteAllowed(w, r, current) {
		return
	}
	if err := s.store.DeleteServiceCheck(current.ID); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "service check not found")
		return
	}
	s.recordServiceCheck(r, domain.ServiceCheck{ID: current.ID, NodeID: current.NodeID, Service: current.Service, Name: current.Name}, &current, "deleted")
	w.WriteHeader(http.StatusNoContent)
}

// checkWriteAllowed answers whether this caller may write a check about this
// node's service: the node exists, it runs services, and the caller holds the
// grant for it.
func (s *Server) checkWriteAllowed(w http.ResponseWriter, r *http.Request, check domain.ServiceCheck) bool {
	resource, found := s.store.Resource(check.NodeID)
	if !found {
		writeError(w, http.StatusBadRequest, "node_not_found", fmt.Sprintf("node %s not found", check.NodeID))
		return false
	}
	if !runsServices(resource) {
		writeError(w, http.StatusBadRequest, "node_not_found", fmt.Sprintf("%s is not a node or hypervisor, so it runs no services", check.NodeID))
		return false
	}
	if !s.authorizeResourceTarget(r, "protection-groups", "update", check.NodeID) {
		writeError(w, http.StatusForbidden, "access_denied", fmt.Sprintf("node %s scope is not assigned", check.NodeID))
		return false
	}
	return true
}

// validateServiceCheck answers for a check a person wrote. current is the
// stored check for an edit and nil for a new one, so the per-service bound
// counts the checks that would exist afterwards.
func (s *Server) validateServiceCheck(r *http.Request, check *domain.ServiceCheck, current *domain.ServiceCheck) (string, error) {
	check.Name = strings.TrimSpace(check.Name)
	if err := validateName(check.Name); err != nil {
		return "fields_required", err
	}
	if !validServiceName(check.Service) {
		return "invalid_service", fmt.Errorf("a service name is 1 to %d characters of letters, digits, and . _ - @ :", serviceNameLimit)
	}
	if !check.Kind.Valid() {
		return "invalid_kind", fmt.Errorf("a service check kind is one of %v", domain.ServiceCheckKinds)
	}
	check.Note = strings.TrimSpace(check.Note)
	if len(check.Note) > domain.ServiceCheckNoteLimit {
		return "invalid_note", fmt.Errorf("a note is at most %d characters", domain.ServiceCheckNoteLimit)
	}
	if check.Port < 1 || check.Port > 65535 {
		return "invalid_port", fmt.Errorf("port is 1 to 65535: the port this service answers on")
	}
	switch {
	case check.TimeoutSeconds == 0:
		check.TimeoutSeconds = domain.ServiceCheckTimeoutDefault
	case check.TimeoutSeconds < domain.ServiceCheckTimeoutMin || check.TimeoutSeconds > domain.ServiceCheckTimeoutMax:
		return "invalid_timeout", fmt.Errorf("timeoutSeconds is %d to %d, or absent for the default of %d",
			domain.ServiceCheckTimeoutMin, domain.ServiceCheckTimeoutMax, domain.ServiceCheckTimeoutDefault)
	}
	if code, err := s.validateCheckAddress(r, check); err != nil {
		return code, err
	}
	if code, err := s.validateCheckKindBlocks(check); err != nil {
		return code, err
	}
	return s.validateChecksPerService(check, current)
}

// validateCheckAddress puts the address through the rules that decide what
// this server may dial, at the moment it is written down.
//
// A name nothing answers for yet is kept. On a disaster day the name is one of
// the things that moves, so refusing a declaration because the name does not
// resolve today would refuse exactly the check a failover needs. A name that
// does resolve, to an address the rules refuse, is refused here and again when
// it is dialled.
func (s *Server) validateCheckAddress(r *http.Request, check *domain.ServiceCheck) (string, error) {
	check.Address = strings.TrimSpace(check.Address)
	if check.Address == "" {
		return "fields_required", fmt.Errorf("address is required: where this server dials to reach the service")
	}
	if len(check.Address) > nameLimit {
		return "invalid_address", fmt.Errorf("address is longer than %d characters", nameLimit)
	}
	if !isLiteral(check.Address) {
		resolve := s.outbound.resolve
		if resolve == nil {
			resolve = systemResolver
		}
		if _, err := resolve(r.Context(), check.Address); err != nil {
			return "", nil
		}
	}
	if _, err := s.outbound.addressesFor(r.Context(), check.Address); err != nil {
		return "invalid_address", err
	}
	return "", nil
}

// validateCheckKindBlocks answers for the part of the declaration that belongs
// to the kind, and refuses a block that belongs to another kind rather than
// ignoring it: a block that is ignored is an expectation the operator believes
// is being checked.
func (s *Server) validateCheckKindBlocks(check *domain.ServiceCheck) (string, error) {
	if check.Kind.IsDatabase() {
		if check.HTTP != nil {
			return "invalid_http", fmt.Errorf("a %s check carries no http block", check.Kind)
		}
		return s.validateDatabaseCheck(check)
	}
	if check.Database != nil {
		return "invalid_database", fmt.Errorf("a %s check carries no database block", check.Kind)
	}
	if check.Kind == domain.ServiceCheckTCP {
		if check.HTTP != nil {
			return "invalid_http", fmt.Errorf("a tcp check carries no http block: it opens a connection and reads nothing")
		}
		return "", nil
	}
	return s.validateHTTPCheck(check)
}

func (s *Server) validateHTTPCheck(check *domain.ServiceCheck) (string, error) {
	if check.HTTP == nil {
		return "invalid_http", fmt.Errorf("an http check needs an http block: the method, the path and the statuses it accepts")
	}
	request := check.HTTP
	request.Method = strings.ToUpper(strings.TrimSpace(request.Method))
	if request.Method == "" {
		request.Method = http.MethodGet
	}
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		return "invalid_http", fmt.Errorf("an http check asks with GET or HEAD: a check is a read, and this server does not POST into a service to find out whether it is up")
	}
	request.Path = strings.TrimSpace(request.Path)
	if request.Path == "" {
		request.Path = "/"
	}
	if !strings.HasPrefix(request.Path, "/") {
		return "invalid_http", fmt.Errorf("path starts with /, as in /healthz")
	}
	if len(request.Path) > domain.ServiceCheckPathLimit {
		return "invalid_http", fmt.Errorf("path is at most %d characters", domain.ServiceCheckPathLimit)
	}
	if _, err := url.ParseRequestURI(request.Path); err != nil {
		return "invalid_http", fmt.Errorf("path is not a path: %s", request.Path)
	}
	if len(request.AcceptStatus) == 0 {
		request.AcceptStatus = []int{http.StatusOK}
	}
	if len(request.AcceptStatus) > domain.ServiceCheckStatusLimit {
		return "invalid_http", fmt.Errorf("acceptStatus names at most %d status codes", domain.ServiceCheckStatusLimit)
	}
	for _, status := range request.AcceptStatus {
		if status < 100 || status > 599 {
			return "invalid_http", fmt.Errorf("%d is not a status code an HTTP service answers with", status)
		}
	}
	if len(request.BodyContains) > domain.ServiceCheckTextLimit {
		return "invalid_http", fmt.Errorf("bodyContains is at most %d characters", domain.ServiceCheckTextLimit)
	}
	if request.BodyContains != "" && request.Method == http.MethodHead {
		return "invalid_http", fmt.Errorf("a HEAD asks for no body, so it cannot be checked for text; ask with GET")
	}
	return s.validateCheckTrust(&request.Trust, "http")
}

func (s *Server) validateDatabaseCheck(check *domain.ServiceCheck) (string, error) {
	if check.Database == nil {
		return "invalid_database", fmt.Errorf("a %s check needs a database block: the credential this server connects with", check.Kind)
	}
	connection := check.Database
	connection.Database = strings.TrimSpace(connection.Database)
	if len(connection.Database) > protectionNameLimit {
		return "invalid_database", fmt.Errorf("a database name is at most %d characters", protectionNameLimit)
	}
	switch {
	case check.Kind == domain.ServiceCheckPostgreSQL && connection.Database == "":
		return "invalid_database", fmt.Errorf("a postgresql check names the database to connect to: there is no PostgreSQL connection without one")
	case check.Kind == domain.ServiceCheckMySQL && connection.Database != "":
		return "invalid_database", fmt.Errorf("a mysql check names no database: it connects to the server and reads the server's own settings")
	}
	if strings.TrimSpace(connection.CredentialRef) == "" {
		return "invalid_database", fmt.Errorf("a database check names a credential: the file in %s holding the user this server connects as", credentialDirSetting)
	}
	// The credential is read now, so a reference that is wrong is found when
	// it is saved rather than on a disaster day. Nothing read is kept, and
	// nothing read reaches this answer.
	fields, err := s.credentials.fields(connection.CredentialRef, []string{"username"}, []string{"password"})
	if err != nil {
		return "invalid_credential", err
	}
	connection.ClientCertificateRef = strings.TrimSpace(connection.ClientCertificateRef)
	if connection.ClientCertificateRef != "" {
		if _, err := s.credentials.pem(connection.ClientCertificateRef); err != nil {
			return "invalid_credential", err
		}
	}
	if code, err := s.validateCheckTrust(&connection.Trust, string(check.Kind)); err != nil {
		return code, err
	}
	// A certificate is presented during a TLS handshake and nowhere else, so a
	// check with one and no trust mode would never present it. Refused rather
	// than ignored: a certificate that is ignored is an operator believing
	// their database is being asked to prove who it is.
	if connection.ClientCertificateRef != "" && !connection.Trust.Uses() {
		return "invalid_database", fmt.Errorf("credential %s holds a client certificate and this check uses no TLS, so the certificate would never be presented; name a certificate authority or a pinned certificate", connection.ClientCertificateRef)
	}
	// A password that would cross a connection nothing encrypted is refused.
	// The database's own host-based rules, or a client certificate, are the
	// shapes that need no secret at all and no TLS to keep one safe.
	if fields["password"] != "" && !connection.Trust.Uses() {
		return "invalid_database", fmt.Errorf("credential %s names a password and this check uses no TLS, so the password would cross the network in the open; name a certificate authority or a pinned certificate, or use a credential with no password and let the database decide by its own host-based rules", connection.CredentialRef)
	}
	return "", nil
}

// validateCheckTrust answers for how a certificate is checked. A mode with
// nothing to check against is refused here as well as when the client is
// built, because the operator reading the refusal is the one who can fix it.
func (s *Server) validateCheckTrust(trust *domain.ServiceCheckTrust, kind string) (string, error) {
	trust.Mode = strings.TrimSpace(trust.Mode)
	trust.ServerName = strings.TrimSpace(trust.ServerName)
	trust.Pin = strings.TrimSpace(trust.Pin)
	trust.CARef = strings.TrimSpace(trust.CARef)
	if len(trust.ServerName) > nameLimit {
		return "invalid_trust", fmt.Errorf("serverName is at most %d characters", nameLimit)
	}
	switch trust.Mode {
	case "":
		if trust.CARef != "" || trust.Pin != "" || trust.ServerName != "" {
			return "invalid_trust", fmt.Errorf("a %s check with no trust mode uses no TLS, so it takes no authority, pin or server name", kind)
		}
		return "", nil
	case trustSystem:
		if trust.CARef != "" || trust.Pin != "" {
			return "invalid_trust", fmt.Errorf("the system authorities are checked against the certificate as it stands, so no authority or pin is named beside them")
		}
		return "", nil
	case trustCA:
		if trust.Pin != "" {
			return "invalid_trust", fmt.Errorf("a certificate is checked against an authority or against a pin, not both")
		}
		if trust.CARef == "" {
			return "invalid_trust", fmt.Errorf("trust mode %q names the credential holding the certificate authority", trustCA)
		}
		if _, err := s.credentials.pem(trust.CARef); err != nil {
			return "invalid_credential", err
		}
		return "", nil
	case trustPin:
		if trust.CARef != "" {
			return "invalid_trust", fmt.Errorf("a certificate is checked against an authority or against a pin, not both")
		}
		if _, err := pinDigest(trust.Pin); err != nil {
			return "invalid_trust", err
		}
		return "", nil
	default:
		return "invalid_trust", fmt.Errorf("trust mode is %q, %q, %q, or absent for a check that uses no TLS", trustCA, trustPin, trustSystem)
	}
}

// validateChecksPerService bounds how many checks one service carries, counted
// as they would be after this write.
func (s *Server) validateChecksPerService(check *domain.ServiceCheck, current *domain.ServiceCheck) (string, error) {
	held := s.store.ServiceChecksOf(check.NodeID, check.Service)
	after := len(held) + 1
	if current != nil && domain.ServiceCheckService(current.NodeID, current.Service) == domain.ServiceCheckService(check.NodeID, check.Service) {
		after = len(held)
	}
	if after > domain.ServiceChecksPerService {
		return "too_many_checks", fmt.Errorf("%s on %s already has the %d checks one service may carry",
			check.Service, check.NodeID, domain.ServiceChecksPerService)
	}
	for _, other := range held {
		if other.ID != check.ID && strings.EqualFold(other.Name, check.Name) {
			return "invalid_name", fmt.Errorf("%s on %s already has a check called %q", check.Service, check.NodeID, check.Name)
		}
	}
	return "", nil
}

// recordServiceCheck writes one change to the audit log, field by field. What
// a recovery was proved by is what a bank is examined on, so a change to the
// question being asked is worth naming rather than recording as a bare "a PUT
// succeeded".
//
// The fields are the record as it is stored, which holds credential references
// and never credentials.
func (s *Server) recordServiceCheck(r *http.Request, after domain.ServiceCheck, before *domain.ServiceCheck, change string) {
	next := checkFields(&after)
	if change == "deleted" {
		next = map[string]json.RawMessage{}
	}
	fields := diffFields(checkFields(before), next)
	s.audit.AddAudit(domain.AuditEvent{
		ID: fmt.Sprintf("audit-%d", time.Now().UnixNano()), Timestamp: time.Now().UTC(), Actor: s.subjectFromRequest(r),
		Action: domain.AuditServiceCheck, Target: "/api/v1/service-checks/" + after.ID, Result: "succeeded", SourceIP: r.RemoteAddr,
		Metadata: map[string]string{
			"scope": r.Header.Get("X-KloudView-Scope"), "checkId": after.ID,
			"nodeId": after.NodeID, "service": auditCut(after.Service, ruleValueLimit),
			"check": auditCut(after.Name, ruleValueLimit), "change": change,
			"fields": plainJSON(fields),
		},
	})
}

// checkFields is a check as the audit log keeps it, by JSON name, with nothing
// the store stamps. A nil check is one that did not exist, so every field
// reads as added.
func checkFields(check *domain.ServiceCheck) map[string]json.RawMessage {
	fields := map[string]json.RawMessage{}
	if check == nil {
		return fields
	}
	_ = json.Unmarshal([]byte(plainJSON(check)), &fields)
	for _, name := range []string{"id", "createdAt", "updatedAt"} {
		delete(fields, name)
	}
	return fields
}
