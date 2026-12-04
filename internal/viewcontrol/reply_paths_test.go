package viewcontrol

import (
	"bytes"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/snonux/homelabfs/internal/fsapi"
	"github.com/snonux/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
)

// These tests drive VIEW_ACK/VIEW_POLL through the real durable endpoint
// worker. Every spec-defined outcome must arrive as a reply; anything else must
// reach the reader as an explicit error (IO), never as a cell that answers
// WouldBlock until the guest's 30 s transport deadline.

// transportAttempt is execute over the transport, returning the payload or the
// definitive read error.
func (r *rig) transportAttempt(i int, op string, payload any) (json.RawMessage, error) {
	r.t.Helper()
	r.cells[i]++
	raw, err := canonical(payload)
	must(r.t, err)
	protocol := guestbridge.ViewProtocol()
	command := guestbridge.Command{Cell: r.cells[i], Context: r.scopes[i], Protocol: &protocol, Op: op, Payload: raw}
	if transportControl(command) {
		command.Reclaim = r.transportReclaim[i]
	}
	r.transportWrite(i, command)
	node := r.natives[i].Endpoint.ResultNode
	if op == "VIEW_POLL" {
		node = r.natives[i].Endpoint.RecallNode
	}
	deadline := time.Now().Add(answerBound)
	for {
		wire, err := r.transport[i].Read(r.t.Context(), r.natives[i], node, command.Cell*guestbridge.CellStride, 32768)
		if errors.Is(err, fsapi.WouldBlock) {
			if time.Now().After(deadline) {
				r.t.Fatalf("%s cell %d left unanswered (silent)", op, command.Cell)
			}
			time.Sleep(time.Millisecond)
			continue
		}
		if err != nil {
			// The refused cell already consumed the donor it reclaimed, and
			// holds its own credit without a response to reclaim later.
			if command.Reclaim != nil {
				r.transportReclaim[i] = nil
			}
			return nil, err
		}
		frame, err := guestbridge.DecodeFrame(wire)
		must(r.t, err)
		if transportControl(command) {
			r.transportReclaim[i] = &guestbridge.Ack{Cell: command.Cell, ResponseHash: hash(frame.Data)}
		}
		var envelope struct{ Payload json.RawMessage }
		must(r.t, json.Unmarshal(frame.Data, &envelope))
		return envelope.Payload, nil
	}
}

// startReleaseRecall acquires and releases a DOMAIN lease so a recall with a
// RECALL event for domain 0 exists, and returns the STOPPED ACK payload.
func (r *rig) startReleaseRecall() json.RawMessage {
	r.t.Helper()
	_, granted := r.acquire(0, guestbridge.ViewAccess{Kind: "DOMAIN"}, "READ")
	payload := map[string]any{"request": r.controlTicket(0), "lease": granted.Lease}
	if pending := r.view(0, "VIEW_RELEASE", payload); pending.Status != "PENDING" {
		r.t.Fatalf("release %+v", pending)
	}
	return r.stoppedPayload(0, r.emptyManifest())
}

func requireAckStatus(t *testing.T, raw json.RawMessage, err error, want string) {
	t.Helper()
	if err != nil || status(raw) != want {
		t.Fatalf("VIEW_ACK reply %s %v, want %s", raw, err, want)
	}
}

func TestTransportViewAckRepliesSpecStatus(t *testing.T) {
	r := newRig(t)
	r.useDurableTransport()
	stopped := r.startReleaseRecall()
	// The observer has not measured STOPPED yet: BLOCKED, resent unchanged.
	raw, err := r.transportAttempt(0, "VIEW_ACK", stopped)
	requireAckStatus(t, raw, err, "BLOCKED")
	// Recovery follows a disconnect that discarded learned ACKs; guest RESUME
	// stays blocked, so it cannot clear for this session: error reply.
	r.controller.mu.Lock()
	r.controller.state.Recovery = true
	r.controller.mu.Unlock()
	r.physical("VIEW_ACK", json.RawMessage(stopped))
	if _, err = r.transportAttempt(0, "VIEW_ACK", stopped); !errors.Is(err, fsapi.IO) {
		t.Fatalf("recovering VIEW_ACK %v, want error reply", err)
	}
	r.controller.mu.Lock()
	r.controller.state.Recovery = false
	r.controller.mu.Unlock()
	// An ACK for a sequence that was never issued cannot acknowledge current work.
	var wrong map[string]json.RawMessage
	must(t, json.Unmarshal(stopped, &wrong))
	wrong["sequence"] = json.RawMessage("7")
	stale := mustRaw(t, wrong)
	r.physical("VIEW_ACK", stale)
	raw, err = r.transportAttempt(0, "VIEW_ACK", stale)
	requireAckStatus(t, raw, err, "STALE")
	raw, err = r.transportAttempt(0, "VIEW_ACK", stopped)
	requireAckStatus(t, raw, err, "ACCEPTED")
	// A poisoned controller has no spec reply: explicit error, not silence.
	r.controller.poisoned.Store(true)
	if _, err = r.transportAttempt(0, "VIEW_ACK", stopped); !errors.Is(err, fsapi.IO) {
		t.Fatalf("poisoned VIEW_ACK %v, want error reply", err)
	}
}

// releaseGate keeps a VIEW_RELEASE unanswered after the controller saved its
// recall (aq4). One worker runs both VIEW_RELEASE and VIEW_POLL, from
// execution to publication, so a poll can run in between only if the release
// is refused after the save and retried. The gate makes the controller's own
// CheckResponse refuse it: CheckResponse authorizes the request first, and
// the gate takes the controller's lock there, so its TryLock fails. The
// release's next attempt gives the lock back, and the gate refuses every
// attempt until open is closed.
//
// A test can fail before that next attempt, or after the transport stopped
// its worker, with the lock still held. stop, its cleanup, gives it back, so
// that Controller.Close cannot hang.
type releaseGate struct {
	controller *Controller
	refused    chan struct{} // closed once the gate holds the lock in CheckResponse
	open       chan struct{}
	mu         sync.Mutex // guards the rest, also against stop
	taken      bool
	held       bool // the gate holds controller.mu
	stopped    bool
}

// newReleaseGate installs a gate in r's facts. Its cleanup runs before the
// ones that r and its transports registered earlier.
func newReleaseGate(r *rig) *releaseGate {
	g := &releaseGate{controller: r.controller, refused: make(chan struct{}), open: make(chan struct{})}
	r.t.Cleanup(g.stop)
	r.facts.mu.Lock()
	r.facts.onAuthorize = g.authorize
	r.facts.mu.Unlock()
	return g
}

// stop gives back the controller's lock if the gate holds it, and makes the
// gate allow everything from then on.
func (g *releaseGate) stop() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stopped = true
	if g.held {
		g.held = false
		g.controller.mu.Unlock()
	}
}

func (g *releaseGate) authorize(op string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if op != "VIEW_RELEASE" || g.stopped {
		return nil
	}
	if g.held {
		g.held = false
		g.controller.mu.Unlock()
	}
	if !g.taken {
		if !g.controller.mu.TryLock() {
			return nil // ExchangeView checks authorization again under its lock
		}
		if g.controller.state.Recall == nil {
			g.controller.mu.Unlock()
			return nil
		}
		g.taken, g.held = true, true
		close(g.refused)
		return nil
	}
	select {
	case <-g.open:
		return nil
	default:
		return fsapi.WouldBlock
	}
}

// send writes one control command of domain i, without a reclaim and
// without reading its answer.
func (r *rig) send(i int, op string, payload any) guestbridge.Command {
	r.t.Helper()
	r.cells[i]++
	raw, err := canonical(payload)
	must(r.t, err)
	protocol := guestbridge.ViewProtocol()
	command := guestbridge.Command{Cell: r.cells[i], Context: r.scopes[i], Protocol: &protocol, Op: op, Payload: raw}
	r.transportWrite(i, command)
	return command
}

// receive reads the payload of a command that send wrote.
func (r *rig) receive(i int, command guestbridge.Command) json.RawMessage {
	r.t.Helper()
	var envelope struct{ Payload json.RawMessage }
	must(r.t, json.Unmarshal(r.transportRead(i, command), &envelope))
	return envelope.Payload
}

// savedEvent reads domain i's recall event from the controller's ledger file.
func (r *rig) savedEvent(i int) json.RawMessage {
	r.t.Helper()
	var saved ledger
	must(r.t, r.controller.db.View(func(tx *bolt.Tx) error {
		return json.Unmarshal(tx.Bucket([]byte(version)).Get([]byte("state")), &saved)
	}))
	if saved.Recall == nil {
		r.t.Fatal("no recall in the saved ledger")
	}
	return saved.Recall.Events[r.scopes[i].Session]
}

// TestTransportPollBeforeReleaseAnswerGetsEvent (aq4) runs a poll after the
// controller saved a release's recall and before the release is answered
// (releaseGate). The poll must return exactly the saved EVENT: an EMPTY
// there would be a lost or late wakeup. No timing is involved.
func TestTransportPollBeforeReleaseAnswerGetsEvent(t *testing.T) {
	r := newRig(t)
	r.useDurableTransport()
	_, granted := r.acquire(0, guestbridge.ViewAccess{Kind: "DOMAIN"}, "READ")
	gate := newReleaseGate(r)
	release := r.send(0, "VIEW_RELEASE", map[string]any{"request": r.controlTicket(0), "lease": granted.Lease})
	select {
	case <-gate.refused:
	case <-time.After(answerBound):
		t.Fatal("the release never reached CheckResponse with its recall saved")
	}
	saved := r.savedEvent(0)
	pollOnce := func(when string) {
		t.Helper()
		poll := r.send(0, "VIEW_POLL", map[string]any{"domain": r.domains[0], "after_sequence": 0})
		var reply struct {
			Status string
			Event  json.RawMessage
		}
		must(t, json.Unmarshal(r.receive(0, poll), &reply))
		if reply.Status != "EVENT" || !equal(reply.Event, saved) {
			t.Fatalf("poll %s: %s %s, want the saved EVENT %s", when, reply.Status, reply.Event, saved)
		}
	}
	pollOnce("before the release's answer")
	_, err := r.transport[0].Read(t.Context(), r.natives[0], r.natives[0].Endpoint.ResultNode, release.Cell*guestbridge.CellStride, guestbridge.HeaderBytes)
	if !errors.Is(err, fsapi.WouldBlock) {
		t.Fatalf("release read %v, want it still unanswered", err)
	}
	close(gate.open)
	if reply := r.receive(0, release); status(reply) != "PENDING" {
		t.Fatalf("release %s, want PENDING", reply)
	}
	// The EVENT stays until the guest acknowledges it.
	pollOnce("after the release's answer")
}

// TestReleaseGateStopLetsControllerClose (aq4 review 1) covers a test that
// fails while releaseGate holds the controller's lock: without the gate's
// cleanup, Controller.Close waited for that lock until the go test timeout.
// There is no transport here, so no retry can give the lock back first.
func TestReleaseGateStopLetsControllerClose(t *testing.T) {
	r := newRig(t)
	_, granted := r.acquire(0, guestbridge.ViewAccess{Kind: "DOMAIN"}, "READ")
	gate := newReleaseGate(r)
	_, err := r.execute(0, "VIEW_RELEASE", map[string]any{"request": r.controlTicket(0), "lease": granted.Lease})
	if !errors.Is(err, fsapi.WouldBlock) {
		t.Fatalf("release %v, want CheckResponse's refusal", err)
	}
	if r.controller.mu.TryLock() {
		r.controller.mu.Unlock()
		t.Fatal("the gate does not hold the controller's lock")
	}
	gate.stop()
	closed := make(chan error, 1)
	go func() { closed <- r.controller.Close() }()
	select {
	case err := <-closed:
		must(t, err)
	case <-time.After(5 * time.Second):
		r.controller.mu.Unlock() // let this Close and the rig's own finish
		t.Fatal("Controller.Close still waits for the lock that the gate held")
	}
}

func TestTransportViewPollControllerUnavailableIsErrorReply(t *testing.T) {
	for name, set := range map[string]func(*Controller){
		"recovery": func(c *Controller) { c.mu.Lock(); c.state.Recovery = true; c.mu.Unlock() },
		"poisoned": func(c *Controller) { c.poisoned.Store(true) },
		"closed":   func(c *Controller) { must(t, c.Close()) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.useDurableTransport()
			if raw := r.poll(0); string(raw) != emptyPollReply {
				t.Fatalf("baseline poll %s", raw)
			}
			set(r.controller)
			_, err := r.transportAttempt(0, "VIEW_POLL", map[string]any{"domain": r.domains[0], "after_sequence": 0})
			if !errors.Is(err, fsapi.IO) {
				t.Fatalf("%s VIEW_POLL %v, want error reply", name, err)
			}
		})
	}
}

// A poll whose opportunistic progress fails definitively (here the protected
// write of the next phase fails) has no poll reply: explicit error.
// Even a WouldBlock-classed write failure poisons the controller, so it is not
// treated as transient contention.
func TestTransportViewPollProgressFailureIsErrorReply(t *testing.T) {
	for name, crash := range map[string]error{"crash": errors.New("protected write failed"), "would-block": fsapi.WouldBlock} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.useDurableTransport()
			stopped := r.startReleaseRecall()
			r.physical("VIEW_ACK", json.RawMessage(stopped))
			raw, err := r.transportAttempt(0, "VIEW_ACK", stopped)
			requireAckStatus(t, raw, err, "ACCEPTED") // the recall is now in DRAIN
			r.controller.config.Failpoint = func(point string) error {
				if point == "state-protected" {
					return crash
				}
				return nil
			}
			if _, err = r.transportAttempt(0, "VIEW_POLL", map[string]any{"domain": r.domains[0], "after_sequence": 0}); !errors.Is(err, fsapi.IO) {
				t.Fatalf("progress failure VIEW_POLL %v, want error reply", err)
			}
		})
	}
}

// Only classes that clear without changing the ACK are BLOCKED; a real
// Permission refusal, bounds, IO, Unavailable and protocol violations are
// definitive errors so the guest fails promptly instead of resending forever.
func TestAckRefusalClassification(t *testing.T) {
	r := newRig(t)
	raw := json.RawMessage(`{"phase":"STOPPED"}`)
	r.controller.mu.Lock()
	defer r.controller.mu.Unlock()
	for err, want := range map[error]string{fsapi.Stale: "STALE", ErrNotObserved: "BLOCKED", fsapi.WouldBlock: "BLOCKED", fsapi.Busy: "BLOCKED"} {
		reply, e := r.controller.ackRefusal(t.Context(), r.scopes[0], raw, err)
		requireAckStatus(t, reply, e, want)
	}
	for _, err := range []error{fsapi.Permission, fsapi.Unavailable, fsapi.IO, fsapi.NoSpace, fsapi.Invalid, fsapi.Unsupported, errors.New("undecodable manifest")} {
		if reply, e := r.controller.ackRefusal(t.Context(), r.scopes[0], raw, err); e == nil || !errors.Is(e, err) {
			t.Fatalf("%v answered as a reply %s: %v", err, reply, e)
		}
	}
}

// One exact ACK may answer BLOCKED for at most BlockedACKBound; then it gets
// an error reply. Other bytes or a non-BLOCKED reply restart the bound.
func TestTransportBlockedACKIsBounded(t *testing.T) {
	r := newRig(t)
	r.useDurableTransport()
	stopped := r.startReleaseRecall() // no observation: ErrNotObserved
	clock := time.Unix(1_000_000, 0)
	r.controller.mu.Lock()
	r.controller.now = func() time.Time { return clock }
	r.controller.mu.Unlock()
	advance := func(d time.Duration) {
		r.controller.mu.Lock()
		clock = clock.Add(d)
		r.controller.mu.Unlock()
	}
	raw, err := r.transportAttempt(0, "VIEW_ACK", stopped)
	requireAckStatus(t, raw, err, "BLOCKED")
	advance(BlockedACKBound)
	raw, err = r.transportAttempt(0, "VIEW_ACK", stopped)
	requireAckStatus(t, raw, err, "BLOCKED") // exactly at the bound
	// A different ACK (another session's bytes) restarts the clock.
	var other map[string]json.RawMessage
	must(t, json.Unmarshal(stopped, &other))
	other["sequence"] = json.RawMessage("7")
	stale := mustRaw(t, other)
	raw, err = r.transportAttempt(0, "VIEW_ACK", stale)
	requireAckStatus(t, raw, err, "STALE")
	raw, err = r.transportAttempt(0, "VIEW_ACK", stopped)
	requireAckStatus(t, raw, err, "BLOCKED") // fresh bound after the STALE reply
	advance(BlockedACKBound + time.Millisecond)
	if _, err = r.transportAttempt(0, "VIEW_ACK", stopped); !errors.Is(err, fsapi.IO) {
		t.Fatalf("ACK blocked past the bound %v, want error reply", err)
	}
	r.controller.mu.Lock()
	tracked := len(r.controller.blockedACKs)
	r.controller.mu.Unlock()
	if tracked != 0 {
		t.Fatal("bound state retained after its error reply")
	}
}

// A poll whose progress meets a full service queue (NoSpace) or a busy
// provider (Busy) answers from the unchanged state, and progress resumes on
// the next poll. Before, NoSpace became a blocked cell and killed the session.
func TestTransportViewPollTransientProgressStillAnswers(t *testing.T) {
	for _, class := range []error{fsapi.NoSpace, fsapi.Busy} {
		t.Run(class.Error(), func(t *testing.T) {
			r := newRig(t)
			r.useDurableTransport()
			stopped := r.startReleaseRecall()
			r.physical("VIEW_ACK", json.RawMessage(stopped))
			raw, err := r.transportAttempt(0, "VIEW_ACK", stopped)
			requireAckStatus(t, raw, err, "ACCEPTED") // recall now in DRAIN
			r.controller.mu.Lock()
			r.controller.config.Failpoint = func(point string) error {
				if point == "view-capture" {
					return class
				}
				return nil
			}
			r.controller.mu.Unlock()
			poll := map[string]any{"domain": r.domains[0], "after_sequence": 0}
			raw, err = r.transportAttempt(0, "VIEW_POLL", poll)
			if err != nil || status(raw) != "EVENT" {
				t.Fatalf("poll under %v: %s %v", class, raw, err)
			}
			r.controller.mu.Lock()
			phase, poisoned := r.controller.state.Recall.Phase, r.controller.poisoned.Load()
			r.controller.config.Failpoint = nil
			r.controller.mu.Unlock()
			if phase != "DRAIN" || poisoned {
				t.Fatalf("failed progress changed state: phase %s poisoned %v", phase, poisoned)
			}
			raw, err = r.transportAttempt(0, "VIEW_POLL", poll)
			if err != nil || !bytes.Contains(raw, []byte(`"phase":"INSTALL_DRAIN"`)) {
				t.Fatalf("progress did not resume: %s %v", raw, err)
			}
		})
	}
}
