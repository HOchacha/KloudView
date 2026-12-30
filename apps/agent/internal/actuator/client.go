package actuator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"sort"
	"strings"
	"syscall"
	"time"
)

// The agent's side of the socket.
//
// The agent holds no privilege of its own: it asks, and it is told what
// happened. Everything it can ask for is in /etc/kloudview/actions.json, which
// it cannot read and cannot write, so what this client can do is decided by a
// file on the host and not by anything the agent or the server holds.

// DialTimeout bounds opening the socket. A socket activation that does not
// come up is a configuration problem on the host, answered quickly rather than
// waited out inside a recovery step.
const DialTimeout = 10 * time.Second

// dialRetryWait is how long to wait between dials the kernel turned away.
// Short, because what is being waited for is a process starting.
const dialRetryWait = 50 * time.Millisecond

// ClientTimeout bounds one request end to end. It is longer than the engine's
// own step limit on purpose: a promote waits for a cluster to accept writes,
// and the actuator answering late is better than the agent giving up on an
// action that is still under way.
const ClientTimeout = 5 * time.Minute

// Unknown is what the agent reports when the actuator says the host may or may
// not carry the change. It travels to the server as an outcome nobody knows,
// which is a step a person looks at rather than one anything retries.
type Unknown struct{ Detail string }

func (u Unknown) Error() string { return u.Detail }

// NotAnswered is a helper that did not say what its declaration allows: one
// built before the read existed refuses it by name, and one that is not there
// or will not answer says nothing at all.
//
// It is a type and not a string because the one thing a caller must not lose is
// that nobody has said. A helper that has not answered is not a host that
// allows nothing: the first is a helper to update, the second a file to write,
// and a plan that confused them would send an operator to the wrong place. The
// caller reports nothing rather than an empty declaration.
type NotAnswered struct{ Detail string }

func (n NotAnswered) Error() string { return n.Detail }

// Client asks one host's actuator to do something.
type Client struct {
	socket string
	// dial is a seam for tests. Nil dials the real socket.
	dial func(ctx context.Context) (net.Conn, error)
}

// NewClient points at a socket. The default is the one the installer creates.
func NewClient(socket string) *Client {
	if socket == "" {
		socket = SocketPath
	}
	return &Client{socket: socket}
}

// Installed reports whether this host has an actuator to ask. It is what
// decides the agent's "actuator" capability, and so what decides whether the
// server will send this host a procedure that needs one. A stat and not a
// handshake: a handshake at every agent start would write a line into the
// host's journal for every restart of the agent, and what the capability
// claims is that the socket is there, which is exactly what this reads.
func (c *Client) Installed() bool {
	info, err := os.Lstat(c.socket)
	if err != nil {
		return false
	}
	return info.Mode()&fs.ModeSocket != 0
}

// Act sends one action and returns the result as the agent reports it: the
// facts as a compact object, and an error for anything that is not a success.
//
// A refusal and a failure both come back as errors, because from the engine's
// point of view the step did not do what it said. Which it was is in the text,
// and the facts travel either way: a fence that did not hold has to be able to
// say what is still alive.
func (c *Client) Act(ctx context.Context, request Request) (string, error) {
	_, result, err := c.ActWithFacts(ctx, request)
	return result, err
}

// FactDrillRecord is the fact a drill's whole record travels in. It is kept
// out of the step's result line and read by whatever forwards it on.
const FactDrillRecord = "record"

// ActWithFacts is Act with the answer's own facts as well as the line an
// operator reads, for the one caller that needs a value out of them rather
// than the sentence they make.
func (c *Client) ActWithFacts(ctx context.Context, request Request) (map[string]string, string, error) {
	request.Protocol = Protocol
	answer, err := c.send(ctx, request)
	if err != nil {
		return nil, "", err
	}
	result, status, reason := formatFacts(answer), answer.Status, answer.Reason
	return answer.Facts, result, actResult(status, reason)
}

// actResult turns the actuator's own status into this agent's error, or nil.
func actResult(status, reason string) error {
	switch status {
	case StatusSucceeded:
		return nil
	case StatusUnknown:
		return Unknown{Detail: reason}
	case StatusRefused:
		return fmt.Errorf("the actuator on this host refused it: %s", reason)
	case StatusFailed:
		return errors.New(reason)
	default:
		return fmt.Errorf("the actuator answered with a status this agent does not read: %q", clip(status))
	}
}

// Declaration asks the actuator what its declaration allows. Nothing on the
// host moves, so it carries no idempotency key and may be asked on a cycle.
//
// Every way of not getting an answer comes back as NotAnswered and never as a
// declaration: a helper too old to know the read, one that is not installed,
// one that answered a status this build does not read. Each of those means
// nobody has said what this host allows.
func (c *Client) Declaration(ctx context.Context) (Summary, error) {
	answer, err := c.send(ctx, Request{Protocol: Protocol, Action: ActionDeclarationRead})
	if err != nil {
		return Summary{}, NotAnswered{Detail: fmt.Sprintf(
			"the actuator on this host was not able to say what it allows, so nothing is known about it: %v", err)}
	}
	if answer.Status != StatusSucceeded || answer.Declared == nil {
		return Summary{}, NotAnswered{Detail: fmt.Sprintf(
			"the actuator on this host did not say what it allows (%s: %s), so nothing is known about it. "+
				"An actuator installed before this read existed refuses it; reinstall it with the agent installer and --actuator",
			clip(answer.Status), clip(answer.Reason))}
	}
	return *answer.Declared, nil
}

func (c *Client) send(ctx context.Context, request Request) (Response, error) {
	ctx, cancel := context.WithTimeout(ctx, ClientTimeout)
	defer cancel()
	conn, err := c.open(ctx)
	if err != nil {
		return Response{}, fmt.Errorf("the actuator on this host could not be reached at %s, so nothing was done: %w", c.socket, err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return Response{}, err
	}
	if _, err := conn.Write(append(raw, '\n')); err != nil {
		return Response{}, fmt.Errorf("the request could not be sent to the actuator: %w", err)
	}
	var answer Response
	if err := json.NewDecoder(conn).Decode(&answer); err != nil {
		// The request went out and no answer came back. The host may already
		// carry the change, and the actuator's own record is what will say so
		// when the step is delivered again.
		return Response{}, Unknown{Detail: fmt.Sprintf(
			"this agent sent %s to the actuator and read no answer back (%v), so the host may or may not carry the change; the actuator's own record is what decides if this step arrives again",
			request.Action, err)}
	}
	if answer.Protocol != Protocol {
		return Response{}, fmt.Errorf("the actuator speaks protocol %d and this agent speaks %d; reinstall the actuator with the agent installer so the two match", answer.Protocol, Protocol)
	}
	return answer, nil
}

func (c *Client) open(ctx context.Context) (net.Conn, error) {
	// A refused connection is retried, and it is safe to retry because
	// nothing has been sent: a dial that failed carried no request, so this
	// cannot do an action twice. Measured on a live host: when socket
	// activation starts the actuator, nothing accepts for as long as the
	// process takes to come up, the socket's backlog fills, and the kernel
	// answers the rest with EAGAIN. A burst of requests arriving together
	// then gets "resource temporarily unavailable" for most of them, which
	// would reach an operator as a failed recovery step for no reason.
	deadline := time.Now().Add(DialTimeout)
	for attempt := 0; ; attempt++ {
		conn, err := c.dialOnce(ctx)
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) || !refusedConnection(err) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(dialRetryWait):
		}
	}
}

func (c *Client) dialOnce(ctx context.Context) (net.Conn, error) {
	if c.dial != nil {
		return c.dial(ctx)
	}
	dialer := net.Dialer{Timeout: DialTimeout}
	return dialer.DialContext(ctx, "unix", c.socket)
}

// refusedConnection is a dial the kernel turned away because nothing was
// accepting yet, as against a socket that is not there at all. The first is
// worth waiting for; the second means no actuator is installed and waiting
// would only make the step slower before it says the same thing.
func refusedConnection(err error) bool {
	return errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.ECONNREFUSED)
}

// formatFacts is the result line the engine keeps and the console shows. Sorted
// so the same answer reads the same way twice, and compact because a step's
// result is read in a timeline.
func formatFacts(answer Response) string {
	if len(answer.Facts) == 0 {
		if answer.Repeat {
			return "answered from the actuator's own record; nothing on this host moved"
		}
		return ""
	}
	keys := make([]string, 0, len(answer.Facts))
	for key := range answer.Facts {
		// The drill record is a document and goes to the server by its own
		// route. Flattening it into a step's result line would put a few
		// kilobytes of JSON in a timeline and tell the reader less than the
		// handful of facts beside it already do.
		if key == FactDrillRecord {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys)+1)
	for _, key := range keys {
		parts = append(parts, key+"="+answer.Facts[key])
	}
	line := strings.Join(parts, " ")
	if answer.Repeat {
		line += " (answered from the actuator's own record; nothing on this host moved)"
	}
	return line
}
