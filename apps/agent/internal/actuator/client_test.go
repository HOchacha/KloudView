package actuator

import (
	"context"
	"encoding/json"
	"net"
	"syscall"
	"testing"
	"time"
)

// answeringConnection is one end of a pipe with the given answer already on
// its way, which is all the client needs: it writes one line and reads one.
func answeringConnection(t *testing.T, answer Response) net.Conn {
	t.Helper()
	ours, theirs := net.Pipe()
	go func() {
		defer theirs.Close()
		raw, err := json.Marshal(answer)
		if err != nil {
			return
		}
		// The request is drained first: net.Pipe is unbuffered, so the
		// client's write blocks until something reads it.
		buffer := make([]byte, 4096)
		_, _ = theirs.Read(buffer)
		_, _ = theirs.Write(append(raw, '\n'))
	}()
	t.Cleanup(func() { ours.Close() })
	return ours
}

// A dial the kernel turns away is waited out, not reported. Socket activation
// leaves nothing accepting for as long as the actuator takes to start, so the
// backlog fills and the kernel answers the rest with EAGAIN; a live host with
// a backlog of 16 refused 23 of 40 requests sent at once. Retrying is safe
// because nothing was sent: a dial that failed carried no request.
func TestADialTheKernelTurnsAwayIsWaitedOut(t *testing.T) {
	refusals := 0
	client := NewClient("/run/does-not-matter.sock")
	client.dial = func(ctx context.Context) (net.Conn, error) {
		if refusals < 3 {
			refusals++
			return nil, &net.OpError{Op: "dial", Net: "unix", Err: syscall.EAGAIN}
		}
		return answeringConnection(t, Response{Protocol: Protocol, Status: StatusSucceeded,
			Outcome: "restarted", Facts: map[string]string{"unit": "kv-dract-target.service"}}), nil
	}
	facts, err := client.Act(context.Background(), Request{
		Action: ActionServiceRestart, Key: "0123456789abcdef0123456789abcdef",
		Parameters: []byte(`{"unit":"kv-dract-target.service"}`),
	})
	if err != nil {
		t.Fatalf("a dial that was turned away three times was not waited out: %v (%s)", err, facts)
	}
	if refusals != 3 {
		t.Errorf("the client stopped retrying after %d", refusals)
	}
}

// A socket that is not there at all is not waited for. There is no actuator on
// the host, and waiting would only make the step slower before it says so.
func TestAMissingSocketIsNotWaitedFor(t *testing.T) {
	client := NewClient("/run/kv-dract-nothing-here.sock")
	tried := 0
	client.dial = func(ctx context.Context) (net.Conn, error) {
		tried++
		return nil, &net.OpError{Op: "dial", Net: "unix", Err: syscall.ENOENT}
	}
	started := time.Now()
	if _, err := client.Act(context.Background(), Request{
		Action: ActionServiceRestart, Key: "0123456789abcdef0123456789abcdef",
		Parameters: []byte(`{"unit":"kv-dract-target.service"}`),
	}); err == nil {
		t.Fatal("a socket that is not there was reported as reachable")
	}
	if tried != 1 {
		t.Errorf("a missing socket was dialled %d times", tried)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Errorf("a missing socket took %v to report", elapsed)
	}
}
