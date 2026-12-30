package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// A management controller, as a test needs one: it can answer correctly, lie,
// hang, answer late, redirect, belong to another server, take a request and do
// nothing, and die with the power it was told to cut. Every one of those looks
// like a working fence from somewhere, and only one of them is one.
//
// It speaks enough Redfish for this server to work against: the system
// collection, one system, its network interfaces and the reset action. Nothing
// here contacts anything; it listens on loopback with a certificate of its own.

type redfishFake struct {
	*tlsFake
	mu sync.Mutex

	// state is the power state it reports, as a controller writes it.
	state string
	// macs are the interfaces it reports for the system. Empty is a controller
	// that reports none, which is a real answer from a cut-down BMC.
	macs                []string
	uuid, serial, model string
	// systems is how many systems its collection lists. More than one is a
	// blade chassis, which this server refuses to guess at.
	systems int
	// allowable is what it advertises for ResetType. Empty advertises nothing,
	// which is also what many controllers do.
	allowable []string

	// username and password are what it demands.
	username, password string

	// --- the ways it misbehaves ---

	// acceptAndDoNothing takes a reset and never changes its state. A
	// controller whose request queue is wedged behaves exactly like this.
	acceptAndDoNothing bool
	// reportsAfterOff is what it reports once it has carried out a power-off,
	// where that is not the truth. A controller that really cuts the power and
	// then misreports the state is a different fault from one that reports a
	// state it never reached, and only this one gets past a product that sends
	// the cut: the words are false and the action was real.
	reportsAfterOff string
	// dieOnReset stops it answering once it has taken a reset: what a
	// controller that shares its server's power supply does.
	dieOnReset bool
	// dead stops it answering at all.
	dead bool
	// delay is how long each answer takes.
	delay time.Duration
	// resetStatus overrides the status of the reset answer.
	resetStatus int
	// redirectTo sends every caller somewhere else.
	redirectTo string
	// unauthorised answers 401 with a body that quotes what it was sent, which
	// is how a real controller tells you the login was wrong and is a place a
	// password could leak back out.
	unauthorised bool

	// --- what it saw ---

	resets  []string
	authFor []string
	reads   int
}

// startRedfishFake is a controller that works: it is on, it reports one
// interface, and cutting its power switches it off.
func startRedfishFake(t *testing.T, macs ...string) *redfishFake {
	t.Helper()
	fake := &redfishFake{
		state: "On", macs: macs, systems: 1,
		uuid: "4c4c4544-0043-3610-8057-b3c04f565432", serial: "ABC123", model: "PowerEdge R650",
		allowable: []string{"On", "ForceOff", "GracefulShutdown", "ForceRestart"},
		username:  "kloudview-fence", password: "Sgk8s!ecret-controller",
	}
	fake.tlsFake = startTLSFake(t, "bmc.example.invalid", fake)
	return fake
}

func (f *redfishFake) set(change func(*redfishFake)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *redfishFake) sawResets() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.resets...)
}

func (f *redfishFake) powerState() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *redfishFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	dead, delay, redirect, unauthorised := f.dead, f.delay, f.redirectTo, f.unauthorised
	username, password := f.username, f.password
	f.mu.Unlock()

	if dead {
		// A controller with no power does not refuse a connection politely; it
		// takes it and says nothing until the caller gives up.
		hijack, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			time.Sleep(2 * time.Second)
			_ = hijack.Close()
		}
		return
	}
	if delay > 0 {
		time.Sleep(delay)
	}
	if redirect != "" {
		http.Redirect(w, r, redirect, http.StatusFound)
		return
	}
	user, pass, _ := r.BasicAuth()
	f.set(func(f *redfishFake) { f.authFor = append(f.authFor, r.URL.Path) })
	if unauthorised {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		// A real controller tells you what it refused. If this server copies
		// that into an error, a password walks out through the log.
		_, _ = fmt.Fprintf(w, `{"error":{"message":"login failed for %s with password %s"}}`, user, pass)
		return
	}
	if user != username || pass != password {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"authentication required"}}`))
		return
	}

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/redfish/v1/Systems":
		f.writeSystemCollection(w)
	case r.Method == http.MethodGet && r.URL.Path == "/redfish/v1/Systems/1":
		f.writeSystem(w)
	case r.Method == http.MethodGet && r.URL.Path == "/redfish/v1/Systems/1/EthernetInterfaces":
		f.writeInterfaceCollection(w)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/redfish/v1/Systems/1/EthernetInterfaces/"):
		f.writeInterface(w, strings.TrimPrefix(r.URL.Path, "/redfish/v1/Systems/1/EthernetInterfaces/"))
	case r.Method == http.MethodPost && r.URL.Path == "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset":
		f.reset(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"no such resource"}}`))
	}
}

func (f *redfishFake) writeSystemCollection(w http.ResponseWriter) {
	f.mu.Lock()
	count := f.systems
	f.mu.Unlock()
	members := []map[string]string{}
	for index := 1; index <= count; index++ {
		members = append(members, map[string]string{"@odata.id": fmt.Sprintf("/redfish/v1/Systems/%d", index)})
	}
	writeFakeJSON(w, map[string]any{"Members": members, "Members@odata.count": count})
}

func (f *redfishFake) writeSystem(w http.ResponseWriter) {
	f.mu.Lock()
	f.reads++
	body := map[string]any{
		"@odata.id": "/redfish/v1/Systems/1", "Id": "1", "Name": "System",
		"UUID": f.uuid, "SerialNumber": f.serial, "Model": f.model, "PowerState": f.state,
		"EthernetInterfaces": map[string]string{"@odata.id": "/redfish/v1/Systems/1/EthernetInterfaces"},
		"Actions": map[string]any{
			"#ComputerSystem.Reset": map[string]any{
				"target":                            "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset",
				"ResetType@Redfish.AllowableValues": f.allowable,
			},
		},
	}
	f.mu.Unlock()
	writeFakeJSON(w, body)
}

func (f *redfishFake) writeInterfaceCollection(w http.ResponseWriter) {
	f.mu.Lock()
	count := len(f.macs)
	f.mu.Unlock()
	members := []map[string]string{}
	for index := range count {
		members = append(members, map[string]string{"@odata.id": fmt.Sprintf("/redfish/v1/Systems/1/EthernetInterfaces/%d", index)})
	}
	writeFakeJSON(w, map[string]any{"Members": members, "Members@odata.count": count})
}

func (f *redfishFake) writeInterface(w http.ResponseWriter, index string) {
	f.mu.Lock()
	macs := append([]string(nil), f.macs...)
	f.mu.Unlock()
	for at, mac := range macs {
		if fmt.Sprint(at) == index {
			writeFakeJSON(w, map[string]any{"Id": index, "MACAddress": mac, "PermanentMACAddress": mac})
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"error":{"message":"no such interface"}}`))
}

func (f *redfishFake) reset(w http.ResponseWriter, r *http.Request) {
	var body struct{ ResetType string }
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	f.resets = append(f.resets, body.ResetType)
	status := f.resetStatus
	if !f.acceptAndDoNothing {
		switch body.ResetType {
		case "ForceOff":
			f.state = "Off"
			if f.reportsAfterOff != "" {
				f.state = f.reportsAfterOff
			}
		case "On":
			f.state = "On"
		}
	}
	if f.dieOnReset {
		f.dead = true
	}
	f.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":{"message":"the controller refused this request"}}`))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeFakeJSON(w http.ResponseWriter, body map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}
