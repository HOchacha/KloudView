package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Redfish is how this server speaks to a management controller. It is HTTPS and
// JSON, so the whole of it is net/http and encoding/json: the certificate is
// checked against a named authority or a pinned certificate, the connection
// goes only to an address that passed the address rules, and no redirect is
// followed. See outbound.go for all three.
//
// What this client can do is fixed and short: find the system, read what the
// controller says the system is, read the system's network interfaces, read the
// power state, and ask for exactly one of two reset types. There is no general
// "call this Redfish path" anywhere, so no procedure, runbook or API caller can
// reach a controller's firmware update, its virtual media or its own reset.

const (
	// redfishBodyLimit bounds one answer. A system document is a few kilobytes
	// and an interface document a few hundred bytes; a controller that answers
	// with a megabyte is a controller this server stops reading.
	redfishBodyLimit = 256 << 10
	// redfishInterfaceLimit bounds how many of a system's interfaces are read.
	// A server has a handful; reading two hundred would be a controller
	// deciding how long a fence takes.
	redfishInterfaceLimit = 16
	// redfishSystemsPath is the collection every Redfish service has.
	redfishSystemsPath = "/redfish/v1/Systems"
)

// redfishResetTypes is the mapping from what this product asks for to what
// Redfish calls it. ForceOff is a power cut, not a shutdown: a shutdown asks the
// operating system, and the whole reason this exists is an operating system
// that is not answering.
var redfishResetTypes = map[string]string{
	domain.PowerActionOff: "ForceOff",
	domain.PowerActionOn:  "On",
}

// redfishClient speaks to one controller, as one login.
type redfishClient struct {
	client *http.Client
	base   string
	login  credentialLogin
}

// redfishSystem is the part of a system document this server reads.
type redfishSystem struct {
	ID           string `json:"Id"`
	UUID         string `json:"UUID"`
	SerialNumber string `json:"SerialNumber"`
	Model        string `json:"Model"`
	PowerState   string `json:"PowerState"`
	Interfaces   struct {
		ODataID string `json:"@odata.id"`
	} `json:"EthernetInterfaces"`
	Actions struct {
		Reset struct {
			Target    string   `json:"target"`
			Allowable []string `json:"ResetType@Redfish.AllowableValues"`
		} `json:"#ComputerSystem.Reset"`
	} `json:"Actions"`
}

// redfishCollection is any Redfish list.
type redfishCollection struct {
	Members []struct {
		ODataID string `json:"@odata.id"`
	} `json:"Members"`
}

// redfishInterface is one network interface as the controller holds it.
// PermanentMACAddress is the address burnt into the card and MACAddress what it
// is using; a host that has not changed it reports the same for both, and both
// are compared because either may be the one Linux reports.
type redfishInterface struct {
	MACAddress          string `json:"MACAddress"`
	PermanentMACAddress string `json:"PermanentMACAddress"`
}

// redfishClientFor builds the client for one controller: its address through
// the address rules, its certificate checked as the record says, and its login
// read from the credential directory. Everything that can be refused is refused
// here, before anything is sent.
func (s *Server) redfishClientFor(controller domain.PowerController, timeout time.Duration) (*redfishClient, error) {
	if !controller.Kind.CutsPower() {
		return nil, errors.New(controller.Kind.WhyNoPower())
	}
	host, port, err := splitControllerAddress(controller.Address)
	if err != nil {
		return nil, err
	}
	// The rules are read again here and not only when the record was written:
	// a name that was fine when an operator typed it may answer with something
	// else today, and this is the last moment before a socket is opened.
	if _, err := s.outbound.addressesFor(context.Background(), host); err != nil {
		return nil, err
	}
	trust, err := s.controllerTrust(controller, host)
	if err != nil {
		return nil, err
	}
	client, err := s.outbound.httpClient(trust, timeout)
	if err != nil {
		return nil, err
	}
	login, err := s.credentials.login(controller.CredentialRef)
	if err != nil {
		return nil, err
	}
	return &redfishClient{client: client, base: "https://" + net.JoinHostPort(host, port), login: login}, nil
}

// controllerTrust is how this controller's certificate is checked. There is no
// branch that produces a trust with nothing to check against: see tlsTrust.
func (s *Server) controllerTrust(controller domain.PowerController, host string) (tlsTrust, error) {
	switch controller.Verify {
	case domain.PowerVerifyPin:
		return tlsTrust{Mode: trustPin, Pin: controller.Pin}, nil
	case domain.PowerVerifyCA:
		pem, err := s.credentials.pem(controller.CARef)
		if err != nil {
			return tlsTrust{}, err
		}
		name := controller.ServerName
		if name == "" {
			name = host
		}
		return tlsTrust{Mode: trustCA, CAPEM: pem, ServerName: name}, nil
	default:
		return tlsTrust{}, fmt.Errorf("a controller's certificate is checked against a named authority (%s) or a pinned certificate (%s); %q is neither",
			domain.PowerVerifyCA, domain.PowerVerifyPin, controller.Verify)
	}
}

// get reads one Redfish document.
func (c *redfishClient) get(ctx context.Context, path string, into any) error {
	return c.do(ctx, http.MethodGet, path, nil, into)
}

func (c *redfishClient) do(ctx context.Context, method, path string, body []byte, into any) error {
	target, err := url.JoinPath(c.base, path)
	if err != nil {
		return fmt.Errorf("%s is not a path on this controller", path)
	}
	// A controller that answers one request with a path to another is not
	// allowed to send this server off its own address.
	if parsed, err := url.Parse(target); err != nil || !strings.HasPrefix(target, c.base) || parsed.Host == "" {
		return fmt.Errorf("%s is not a path on this controller", path)
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return c.scrub(err.Error())
	}
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.SetBasicAuth(c.login.Username, c.login.Password)
	response, err := c.client.Do(request)
	if err != nil {
		return c.scrub(err.Error())
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		detail := responseDetail(response.Body)
		if detail == "" {
			return fmt.Errorf("the controller answered %d", response.StatusCode)
		}
		return c.scrub(fmt.Sprintf("the controller answered %d: %s", response.StatusCode, detail))
	}
	if into == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, redfishBodyLimit+1))
	if err != nil {
		return c.scrub(err.Error())
	}
	if len(raw) > redfishBodyLimit {
		return fmt.Errorf("the controller answered with more than the %d bytes this server reads", redfishBodyLimit)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("the controller's answer to %s is not the JSON a Redfish service sends", path)
	}
	return nil
}

// scrub takes the credential back out of anything a controller said. A
// controller that refuses a login often quotes what it was sent, and this error
// goes into an API answer, the record of the attempt and the log.
//
// redactSecrets is run as well, because an answer may carry a token of the
// controller's own under a name that pattern already knows.
func (c *redfishClient) scrub(message string) error {
	for _, secret := range []string{c.login.Password, c.login.Username} {
		if len(secret) >= 3 {
			message = strings.ReplaceAll(message, secret, "[REDACTED]")
		}
	}
	return errors.New(redactSecrets(message))
}

// system finds the system this controller's record names and reads it. A
// controller with more than one system and a record that names none is refused:
// a blade chassis holds several servers and guessing which one to switch off is
// the one mistake this whole item exists to prevent.
func (c *redfishClient) system(ctx context.Context, named string) (redfishSystem, error) {
	var system redfishSystem
	if named = strings.TrimSpace(named); named != "" {
		if err := c.get(ctx, redfishSystemsPath+"/"+url.PathEscape(named), &system); err != nil {
			return system, err
		}
		return system, nil
	}
	var collection redfishCollection
	if err := c.get(ctx, redfishSystemsPath, &collection); err != nil {
		return system, err
	}
	switch len(collection.Members) {
	case 0:
		return system, errors.New("the controller lists no system, so there is nothing to switch off")
	case 1:
	default:
		return system, fmt.Errorf("the controller lists more than one system (%d). Name which one this server is, in the controller record, before its power can be cut", len(collection.Members))
	}
	if err := c.get(ctx, collection.Members[0].ODataID, &system); err != nil {
		return system, err
	}
	return system, nil
}

// identity is what the controller says the system is: its interfaces, which are
// what ties it to a server, and its serial and UUID, which are recorded beside
// them for a person.
func (c *redfishClient) identity(ctx context.Context, system redfishSystem) domain.ControllerIdentity {
	identity := domain.ControllerIdentity{UUID: system.UUID, Serial: system.SerialNumber, Model: system.Model}
	path := system.Interfaces.ODataID
	if path == "" {
		return identity
	}
	var collection redfishCollection
	if err := c.get(ctx, path, &collection); err != nil {
		return identity
	}
	for index, member := range collection.Members {
		if index >= redfishInterfaceLimit {
			break
		}
		var item redfishInterface
		if err := c.get(ctx, member.ODataID, &item); err != nil {
			continue
		}
		identity.MACAddresses = append(identity.MACAddresses, item.MACAddress, item.PermanentMACAddress)
	}
	return identity
}

// reset asks the controller for one of the two things it may be asked. The
// reset type is looked up rather than passed through, so nothing a caller
// writes can reach the controller as a reset type.
func (c *redfishClient) reset(ctx context.Context, system redfishSystem, action string) error {
	resetType, ok := redfishResetTypes[action]
	if !ok {
		return fmt.Errorf("%s is not something a controller is asked for", action)
	}
	target := system.Actions.Reset.Target
	if target == "" {
		return errors.New("the controller does not offer a reset for this system, so this server cannot change its power")
	}
	// Where the controller says what it accepts, it is taken at its word rather
	// than sent something it has said it will refuse.
	if allowable := system.Actions.Reset.Allowable; len(allowable) > 0 && !slices.Contains(allowable, resetType) {
		return fmt.Errorf("the controller accepts %s and not %s, so this server cannot %s this server",
			strings.Join(allowable, ", "), resetType, action)
	}
	body, err := json.Marshal(map[string]string{"ResetType": resetType})
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, target, body, nil)
}

// powerState reads the system again and says what the controller reports now.
// An empty state is a controller that did not answer, and err says why.
func (c *redfishClient) powerState(ctx context.Context, named string) (string, error) {
	system, err := c.system(ctx, named)
	if err != nil {
		return "", err
	}
	if system.PowerState == "" {
		return "", errors.New("the controller answered without saying what the power state is")
	}
	return system.PowerState, nil
}
