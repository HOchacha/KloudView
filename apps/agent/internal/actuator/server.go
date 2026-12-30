package actuator

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sync/atomic"
	"time"

	"github.com/kloudview/kloudview/apps/agent/internal/ledger"
)

// StateDir is where the actuator keeps what it must not lose: the record of
// every action it started, the journal of what it was asked, and what each
// fence changed so an unfence can put it back. Root-owned 0700: the agent
// account can neither read it nor write it.
const StateDir = "/var/lib/kloudview-actuator"

const (
	journalName = "journal.log"
	ledgerName  = "ledger"
	fenceName   = "fenced"
)

// maxLedgerRecords bounds the record of started and finished actions. The
// agent's own ledger holds the same number; a record here is a few hundred
// bytes of facts rather than a log capture, so the whole directory stays well
// under a megabyte.
const maxLedgerRecords = 2000

// requestDeadline bounds one request from the moment it is read. It is longer
// than the engine's own five-minute step limit would need, because a promote
// waits for a cluster to accept writes and a fence waits for processes to go.
// A request that outlasts it is answered rather than left open.
const requestDeadline = 4 * time.Minute

// lockWait is how long a request waits for the one before it. Everything the
// actuator does to a host is serialized, so a second request waits; past this
// it is refused as busy rather than queued behind a step the caller has
// already given up on.
const lockWait = 30 * time.Second

// idempotencyKey is the shape the engine mints and the ledger stores. Checked
// here as well as in the ledger so a refusal says what is wrong with it.
var idempotencyKey = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Host is everything the actuator does to the machine. It is an interface
// solely so a test can hold the actuator's own rules -- the declaration, the
// journal, the record, the lock -- against a machine that does nothing. The
// real one is hostOps.
//
// Each method answers with the facts it read after the fact. An error that is
// a Refusal means the host was not touched; any other error means it was tried
// and the host is not where the action says it should be, and the facts that
// come back with it are what is still true.
type Host interface {
	// UnitHold is the one read: how this unit would be held down, asked of
	// systemd without touching anything.
	UnitHold(context.Context, string) UnitHold
	ServiceRestart(context.Context, DeclaredService) (map[string]string, error)
	ServiceStart(context.Context, DeclaredService) (map[string]string, error)
	ServiceFence(context.Context, DeclaredService) (map[string]string, error)
	ServiceUnfence(context.Context, DeclaredService) (map[string]string, error)
	PostgresPromote(context.Context, DeclaredCluster, PromoteParameters) (map[string]string, error)
	VIPAdd(context.Context, DeclaredVIP) (map[string]string, error)
	VIPRemove(context.Context, DeclaredVIP) (map[string]string, error)
	DrillStart(context.Context, DeclaredDrill, DrillParameters) (map[string]string, error)
	DrillStatus(context.Context, DeclaredDrill) (map[string]string, error)
	DrillRelease(context.Context, DeclaredDrill) (map[string]string, error)
}

// Config is how an actuator is built. Every field has a real default; the
// seams exist for tests and for the installer's own check.
type Config struct {
	StateDir        string
	DeclarationPath string
	Loader          Loader
	Host            Host
	// PeerUID is the one account served besides root. Nothing else is
	// answered, whatever it says about itself.
	PeerUID uint32
	Now     func() time.Time
}

// Actuator serves one host. It holds no state about a request between
// requests: the declaration is read again for each one, so an operator who
// narrows the file has narrowed it from the next request.
type Actuator struct {
	declarationPath string
	loader          Loader
	host            Host
	peerUID         uint32
	now             func() time.Time

	book    *ledger.Ledger
	journal *journal
	fences  *fenceStore

	// One lock for the whole machine. Two actions half-done on one host is the
	// state nobody can recover from, and the actions here are rare enough that
	// a second one waiting costs nothing.
	lock chan struct{}

	// lastRequest is when something last asked for anything, so a host that
	// recovers nothing for weeks runs no privileged process in between.
	lastRequest atomic.Int64
}

// LastRequest is when this actuator last answered anything.
func (a *Actuator) LastRequest() time.Time {
	at := a.lastRequest.Load()
	if at == 0 {
		return time.Time{}
	}
	return time.Unix(0, at)
}

// New opens an actuator's state and fails when it cannot: a helper that cannot
// record what it is about to do must not do it.
func New(config Config) (*Actuator, error) {
	state := config.StateDir
	if state == "" {
		state = StateDir
	}
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, fmt.Errorf("the actuator state directory %s could not be created: %w", state, err)
	}
	book, err := ledger.Open(filepath.Join(state, ledgerName), maxLedgerRecords)
	if err != nil {
		return nil, fmt.Errorf("the actuator cannot record what it runs, so it will not run anything: %w", err)
	}
	declaration := config.DeclarationPath
	if declaration == "" {
		declaration = DeclarationPath
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}
	fences := &fenceStore{dir: filepath.Join(state, fenceName)}
	host := config.Host
	if host == nil {
		host = newHostOps(fences, now)
	}
	act := &Actuator{
		declarationPath: declaration,
		loader:          config.Loader,
		host:            host,
		peerUID:         config.PeerUID,
		now:             now,
		book:            book,
		journal:         &journal{path: filepath.Join(state, journalName), now: now},
		fences:          fences,
		lock:            make(chan struct{}, 1),
	}
	act.lastRequest.Store(now().UnixNano())
	return act, nil
}

// Close releases what New opened, and ends a drill this process is running.
// A drill left behind by a process that stopped is a directory full of
// customer data with nothing watching it, so stopping is the one moment this
// helper has to clean up before it goes.
func (a *Actuator) Close() {
	if ops, ok := a.host.(*hostOps); ok {
		ops.drills.stopWorker("")
	}
}

// DrillRunning reports whether this process is running a drill, which is what
// keeps the idle timer from stopping it in the middle of one.
func (a *Actuator) DrillRunning() bool {
	ops, ok := a.host.(*hostOps)
	return ok && ops.drills.Running()
}

// Serve answers connections until ctx is done. One request per connection:
// the answer is written and the connection closed, so there is no session to
// hold open and nothing to resynchronise after a bad request.
func (a *Actuator) Serve(ctx context.Context, listener net.Listener) {
	go func() {
		<-ctx.Done()
		_ = listener.Close()
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Warn("actuator accept failed", "error", err)
			// A listener that keeps failing would spin; a short pause makes it
			// a slow complaint instead.
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		go a.serveConnection(ctx, conn)
	}
}

// serveConnection reads one request, answers it, and closes. The peer's
// credential is read from the connection: who opened it is a fact the kernel
// tells us, and nothing in the request is allowed to stand in for it.
func (a *Actuator) serveConnection(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(a.now().Add(requestDeadline))
	uid, err := peerUID(conn)
	if err != nil {
		// Without a credential there is no caller, so there is no answer
		// either: anything written back would be written to somebody unknown.
		slog.Warn("actuator connection has no peer credential", "error", err)
		return
	}
	request, readErr := readRequest(conn)
	if readErr != nil {
		writeResponse(conn, Response{Protocol: Protocol, Status: StatusRefused, Reason: readErr.Error()})
		return
	}
	writeResponse(conn, a.Handle(ctx, request, uid))
}

// readRequest reads one newline-terminated JSON object, stopping at
// MaxRequestBytes. A line and not "everything until the peer closes": a caller
// that sent its request and waited for the answer without closing its own end
// would otherwise hold this process until the deadline.
func readRequest(conn net.Conn) (Request, error) {
	reader := bufio.NewReader(io.LimitReader(conn, MaxRequestBytes+1))
	raw, err := reader.ReadBytes('\n')
	if err != nil && len(raw) == 0 {
		return Request{}, refuse("the request could not be read: %v", err)
	}
	if len(raw) > MaxRequestBytes {
		return Request{}, refuse("the request is over %d bytes", MaxRequestBytes)
	}
	if err != nil && raw[len(raw)-1] != '\n' {
		return Request{}, refuse("the request did not end in a newline, so this build cannot tell whether all of it arrived")
	}
	var request Request
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return Request{}, refuse("the request is not one this build reads: %v", err)
	}
	return request, nil
}

func writeResponse(conn net.Conn, answer Response) {
	answer.Protocol = Protocol
	raw, err := json.Marshal(answer)
	if err != nil {
		return
	}
	_, _ = conn.Write(append(raw, '\n'))
}

// Handle is one request, start to finish: who asked, whether the declaration
// allows it, what the record already says about the key, the journal line
// before, the action, and the journal line after.
//
// It is the whole of the actuator's policy and it is a plain function of its
// inputs, so every rule in it is testable without a socket, a unit or root.
func (a *Actuator) Handle(ctx context.Context, request Request, uid uint32) Response {
	a.lastRequest.Store(time.Now().UnixNano())
	if uid != 0 && uid != a.peerUID {
		return refused("uid %d is not the account this actuator serves", uid)
	}
	if request.Protocol != Protocol {
		return refused("the request says protocol %d and this actuator speaks %d; reinstall the actuator with the agent installer so the two match",
			request.Protocol, Protocol)
	}
	// The one request that changes nothing, answered before everything that
	// exists to make a change accountable. It takes no idempotency key because
	// there is nothing to be idempotent about, no lock because it moves
	// nothing, and no journal line because the agent asks for it on a cycle and
	// a line per cycle is a journal nobody can read afterwards.
	if request.Action == ActionDeclarationRead {
		return Response{Protocol: Protocol, Status: StatusSucceeded, Declared: a.describe(ctx)}
	}
	if !ActionKnown(request.Action) {
		return refused("%q is not an action this actuator carries out; it carries out %v", clip(request.Action), Actions())
	}
	if !idempotencyKey.MatchString(request.Key) {
		return refused("the request carries no usable idempotency key, so this action could not be recorded before it ran and will not be run")
	}

	// What the declaration allows, read now rather than at startup.
	declared := a.loader.Load(a.declarationPath)
	target, err := a.resolve(declared, request)
	if err != nil {
		answer := a.answerFor(err, nil)
		a.journal.write(request, "begin", Response{}, declared.Digest)
		a.journal.write(request, "end", answer, declared.Digest)
		return answer
	}

	// What this actuator already did under this key. Checked before the lock,
	// so a redelivered step does not wait behind a live one.
	if answer, settled := a.fromRecord(request, declared.Digest); settled {
		return answer
	}

	if !a.acquire(ctx) {
		return refused("another action is already under way on this host and did not finish within %s", lockWait)
	}
	defer a.release()

	// Checked again under the lock: two deliveries of one key that arrived
	// together would otherwise both find no record and both run.
	if answer, settled := a.fromRecord(request, declared.Digest); settled {
		return answer
	}

	// The line goes down before the host is touched. A write that fails is a
	// disk that is full or a journal somebody replaced, and either way an
	// action nobody can account for is not one this helper performs.
	if err := a.journal.write(request, "begin", Response{}, declared.Digest); err != nil {
		return refused("this action was not written to %s, so it was not carried out: %v", a.journal.path, err)
	}
	// The record goes down next, for the same reason and in the same order the
	// agent's ledger uses: started before, finished after.
	if err := a.book.Begin(request.Key, request.StepID); err != nil {
		answer := refused("this action was not recorded, so it was not carried out: %v", err)
		_ = a.journal.write(request, "end", answer, declared.Digest)
		return answer
	}

	facts, runErr := a.run(ctx, target)
	answer := a.answerFor(runErr, facts)
	// The finish replaces the start before the answer goes back. By this line
	// the host has already been touched, and the caller is free to ask again
	// the moment it stops hearing from this process.
	if _, err := a.book.Put(request.Key, request.StepID, answer.Status, factsJSON(answer), answer.Reason); err != nil {
		slog.Warn("actuator outcome not recorded; a repeat of this key will answer that it is unknown",
			"action", request.Action, "key", request.Key, "error", err)
	}
	if err := a.journal.write(request, "end", answer, declared.Digest); err != nil {
		slog.Warn("actuator outcome not journalled", "action", request.Action, "key", request.Key, "error", err)
	}
	return answer
}

// describe is what this host's declaration allows: the names and the verbs read
// out of the file now, and for every unit a fence is declared on, which hold it
// would get and whether systemd can hold it at all, asked of systemd now rather
// than found out during a failover.
//
// The declaration is read here and not held from an earlier request, for the
// same reason every action re-reads it: an operator who narrows the file has
// narrowed it from the next request.
func (a *Actuator) describe(ctx context.Context) *Summary {
	summary := a.loader.Load(a.declarationPath).Summary()
	held := map[string]bool{}
	for _, record := range a.fences.held() {
		held[record.Unit] = true
	}
	for i := range summary.Services {
		service := &summary.Services[i]
		service.Held = held[service.Unit]
		// Only a unit a fence is declared on: there is no fence of the others
		// to describe, and a hold said about one would read as a fence the
		// declaration allows.
		if !service.Allows(VerbFence) {
			continue
		}
		service.Hold, service.CannotHold, service.Reason, service.Remedy = a.host.UnitHold(ctx, service.Unit).Declared()
	}
	return &summary
}

// fromRecord answers a key this actuator has already begun, and says whether
// it did. A finished key is answered from the record; one that started and
// never finished is answered "nobody knows" and is never carried out again.
func (a *Actuator) fromRecord(request Request, digest string) (Response, bool) {
	record, phase := a.book.Lookup(request.Key)
	switch phase {
	case ledger.StepFinished:
		answer := Response{Protocol: Protocol, Status: record.Status, Reason: record.Error, Repeat: true, Facts: factsFrom(record.Result)}
		answer.Outcome = answer.Facts["outcome"]
		_ = a.journal.write(request, "end", answer, digest)
		return answer, true
	case ledger.StepStarted:
		answer := Response{Protocol: Protocol, Status: StatusUnknown, Repeat: true,
			Reason: fmt.Sprintf("this actuator recorded that it started %s at %s and never recorded how it ended, so the host may or may not carry the change; it has not been run again",
				request.Action, record.StartedAt.Format(time.RFC3339))}
		_ = a.journal.write(request, "end", answer, digest)
		return answer, true
	}
	return Response{}, false
}

// acquire takes the host lock, or gives up.
func (a *Actuator) acquire(ctx context.Context) bool {
	select {
	case a.lock <- struct{}{}:
		return true
	default:
	}
	timer := time.NewTimer(lockWait)
	defer timer.Stop()
	select {
	case a.lock <- struct{}{}:
		return true
	case <-timer.C:
		return false
	case <-ctx.Done():
		return false
	}
}

func (a *Actuator) release() { <-a.lock }

// target is one request resolved against the declaration: the action and the
// declared entry it names. Resolving is the whole of the authorisation, and it
// happens before the journal, the record and the lock.
type target struct {
	action  string
	service DeclaredService
	cluster DeclaredCluster
	promote PromoteParameters
	vip     DeclaredVIP
	drill   DeclaredDrill
	start   DrillParameters
}

// resolve turns a request into the declared entry it may act on, or the
// refusal that says it names none.
func (a *Actuator) resolve(declared Declared, request Request) (target, error) {
	switch request.Action {
	case ActionServiceRestart, ActionServiceStart, ActionServiceFence, ActionServiceUnfence:
		var params ServiceParameters
		if err := decodeParameters(request.Parameters, &params); err != nil {
			return target{}, err
		}
		// An unfence is allowed by the same entry that allowed the fence. A
		// host whose declaration was narrowed after a fence must still be able
		// to let the service go, so the verb an unfence needs is "fence".
		verb := VerbFence
		switch request.Action {
		case ActionServiceRestart:
			verb = VerbRestart
		case ActionServiceStart:
			verb = VerbStart
		}
		service, err := declared.Service(params.Unit, verb)
		if err != nil {
			return target{}, Refusal{Reason: err.Error()}
		}
		return target{action: request.Action, service: service}, nil
	case ActionPostgresPromote:
		var params PromoteParameters
		if err := decodeParameters(request.Parameters, &params); err != nil {
			return target{}, err
		}
		cluster, err := declared.Cluster(params.Cluster)
		if err != nil {
			return target{}, Refusal{Reason: err.Error()}
		}
		if params.SystemIdentifier == "" {
			return target{}, refuse("a promote has to name the system identifier it expects; without one it would promote whatever answered")
		}
		if params.SystemIdentifier != cluster.SystemIdentifier {
			return target{}, refuse("the promote expects system identifier %s and %s declares a different one, so this is not the cluster the procedure was written for",
				clip(params.SystemIdentifier), DeclarationPath)
		}
		if params.MinReceiveLSN != "" && !walLSN.MatchString(params.MinReceiveLSN) {
			return target{}, refuse("%q is not a write-ahead log position", clip(params.MinReceiveLSN))
		}
		return target{action: request.Action, cluster: cluster, promote: params}, nil
	case ActionDrillStart:
		var params DrillParameters
		if err := decodeParameters(request.Parameters, &params); err != nil {
			return target{}, err
		}
		drill, err := declared.Drill(params.Drill)
		if err != nil {
			return target{}, Refusal{Reason: err.Error()}
		}
		// A drill of a database names the cluster it believes this backup is
		// of, as a promote does, and for the same reason: a copy of a
		// different database restored under this group's name and counted as
		// a passed drill is a false ready.
		if drill.Restores() {
			if params.SystemIdentifier == "" {
				return target{}, refuse("a drill of a database has to name the system identifier it expects; without one a copy of any database would count as a passed drill")
			}
			if params.SystemIdentifier != drill.SystemIdentifier {
				return target{}, refuse("the drill expects system identifier %s and %s declares a different one, so this is not the database the procedure was written for",
					clip(params.SystemIdentifier), DeclarationPath)
			}
		} else if params.SystemIdentifier != "" {
			return target{}, refuse("the drill %s restores files and not a database, so there is no system identifier for it to match", drill.Name)
		}
		return target{action: request.Action, drill: drill, start: params}, nil
	case ActionDrillStatus, ActionDrillRelease:
		var params DrillNameParameters
		if err := decodeParameters(request.Parameters, &params); err != nil {
			return target{}, err
		}
		// A release is allowed by the same entry that allowed the start, as an
		// unfence is: a host whose declaration was narrowed after a drill began
		// must still be able to remove what it restored.
		drill, err := declared.Drill(params.Drill)
		if err != nil {
			return target{}, Refusal{Reason: err.Error()}
		}
		return target{action: request.Action, drill: drill}, nil
	case ActionVIPAdd, ActionVIPRemove:
		var params VIPParameters
		if err := decodeParameters(request.Parameters, &params); err != nil {
			return target{}, err
		}
		vip, err := declared.VIP(params.VIP)
		if err != nil {
			return target{}, Refusal{Reason: err.Error()}
		}
		return target{action: request.Action, vip: vip}, nil
	}
	return target{}, refuse("%q is not an action this actuator carries out", clip(request.Action))
}

// run carries out one resolved action.
func (a *Actuator) run(ctx context.Context, t target) (map[string]string, error) {
	switch t.action {
	case ActionServiceRestart:
		return a.host.ServiceRestart(ctx, t.service)
	case ActionServiceStart:
		return a.host.ServiceStart(ctx, t.service)
	case ActionServiceFence:
		return a.host.ServiceFence(ctx, t.service)
	case ActionServiceUnfence:
		return a.host.ServiceUnfence(ctx, t.service)
	case ActionPostgresPromote:
		return a.host.PostgresPromote(ctx, t.cluster, t.promote)
	case ActionVIPAdd:
		return a.host.VIPAdd(ctx, t.vip)
	case ActionVIPRemove:
		return a.host.VIPRemove(ctx, t.vip)
	case ActionDrillStart:
		return a.host.DrillStart(ctx, t.drill, t.start)
	case ActionDrillStatus:
		return a.host.DrillStatus(ctx, t.drill)
	case ActionDrillRelease:
		return a.host.DrillRelease(ctx, t.drill)
	}
	return nil, refuse("%q is not an action this actuator carries out", clip(t.action))
}

// answerFor turns what an action returned into the answer that goes back. A
// Refusal is the one case where nothing happened, and it keeps its own status
// because the reader's next move depends on it.
func (a *Actuator) answerFor(err error, facts map[string]string) Response {
	answer := Response{Protocol: Protocol, Facts: facts}
	var refusal Refusal
	switch {
	case err == nil:
		answer.Status = StatusSucceeded
	case errors.As(err, &refusal):
		answer.Status = StatusRefused
		answer.Reason = refusal.Reason
	default:
		answer.Status = StatusFailed
		answer.Reason = err.Error()
	}
	if facts != nil {
		answer.Outcome = facts["outcome"]
	}
	return answer
}

func refused(format string, args ...any) Response {
	return Response{Protocol: Protocol, Status: StatusRefused, Reason: fmt.Sprintf(format, args...)}
}

// factsJSON is what the record keeps of an answer, so a repeat of the key is
// answered with the same facts the first caller was given.
func factsJSON(answer Response) string {
	if len(answer.Facts) == 0 {
		return ""
	}
	raw, err := json.Marshal(answer.Facts)
	if err != nil {
		return ""
	}
	return string(raw)
}

func factsFrom(raw string) map[string]string {
	if raw == "" {
		return nil
	}
	var facts map[string]string
	if err := json.Unmarshal([]byte(raw), &facts); err != nil {
		return map[string]string{"recordUnreadable": "true"}
	}
	return facts
}
