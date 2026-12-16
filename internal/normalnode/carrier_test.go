package normalnode

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// carried is a three-node carrier world with A-B and A-C READY.
func carried(t *testing.T, seed uint64, planner bool) (*simWorld, *memNet, fsapi.UUID) {
	t.Helper()
	w, n := newCarrierWorld(t, seed, planner)
	w.install()
	n.open(roleA, roleB)
	return w, n, n.open(roleA, roleC)
}

// readWire sends C's READ_REQUEST for name to A once and returns its exact
// envelope. Before any publication A refuses it unanswered (no published
// cut), which keeps the session.
func (n *memNet) readWire(name string) []byte {
	w := n.b.w
	v := w.authority.Volumes[0].Volume
	read := record.ReadRequest{Kind: 1, Read: sim.UUID(w.seed, "read/"+name), Volume: v, View: w.view, Object: record.ObjectID{Home: v, Allocation: sim.UUID(1, "root")}, Name: &name,
		Credentials: record.Credentials{UID: roleOwner.UID, GID: roleOwner.GID}}
	if err := n.send(roleC, roleA, read); err != nil {
		w.t.Fatal(err)
	}
	n.settle()
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, sw := range n.wires {
		if c, err := record.DecodeControl(sw.frame.Body); err == nil {
			if r, ok := c.Payload.(record.ReadRequest); ok && r.Read == read.Read {
				return sw.wire
			}
		}
	}
	w.t.Fatal("no READ_REQUEST envelope")
	return nil
}

// forge is an envelope from x to y on their session that x's own carrier
// would never send (its outbound check is bypassed).
func (n *memNet) forge(id fsapi.UUID, x, y int, payload any) []byte {
	w := n.b.w
	body, err := record.EncodeControl(record.NormalControl{Header: n.b.header(x, y), Payload: payload})
	if err != nil {
		w.t.Fatal(err)
	}
	class := controlClass(payload)
	from, to := w.nodes[x].launch, w.nodes[y].launch
	f := transport.Frame{Kind: transport.NormalControl, Class: class, Session: id, Connection: n.links[id][0].conns[class], Source: from.Node, SourceIncarnation: from.Incarnation,
		Destination: to.Node, DestinationIncarnation: to.Incarnation, Correlation: sim.UUID(w.seed, "forged"), Binding: w.authority.Closure, Body: body}
	wire, err := transport.EncodeNormalFrame(f, transport.MaxMessage, runtimeCapability)
	if err != nil {
		w.t.Fatal(err)
	}
	return wire
}

// Deliver never waits for a Replication, role-state or stream lock (x25
// review must-do 2): with A's replication, role and stream locks held it
// still queues, and the worker dispatches once they are released. A full
// inbox refuses the next envelope (fsapi.Busy) and closes its session.
func TestCarrierDeliverHoldsNoNodeLock(t *testing.T) {
	w, n, ac := carried(t, 21, true)
	a := w.nodes[roleA].r
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		t.Fatal(err)
	}
	wire := n.readWire("x")
	a.mu.Lock()
	a.roles.mu.Lock()
	cl.serial.mu.Lock()
	done := make(chan error, 1)
	go func() {
		var err error
		for range maxInbox + 2 {
			if err = n.carriers[roleA].Deliver(transport.Live, wire); err != nil {
				break
			}
		}
		done <- err
	}()
	var waited bool
	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		waited = true
	}
	cl.serial.mu.Unlock() // before any t.Fatal: cleanup needs these locks
	a.roles.mu.Unlock()
	a.mu.Unlock()
	if waited {
		t.Fatal("Deliver waited for a node lock")
	}
	if !errors.Is(err, fsapi.Busy) {
		t.Fatalf("a full inbox accepted: %v", err)
	}
	n.settle()
	if a.SessionReady(ac) {
		t.Fatal("the session of a dropped envelope stayed READY")
	}
}

// Sends from under A's replication lock never call back into it: a send
// only takes the carrier's lock and the peer's Deliver only queues.
func TestCarrierSendHoldsNoNodeLock(t *testing.T) {
	w, n, _ := carried(t, 22, true)
	a := w.nodes[roleA].r
	a.mu.Lock()
	done := make(chan error, 1)
	go func() { done <- n.carriers[roleA].Published(t.Context(), w.nodes[roleC].launch, record.Published{}) }()
	var waited bool
	select {
	case err := <-done: // refused by the codec or delivered; either way it returned
		t.Logf("send returned without A's lock: %v", err)
	case <-time.After(10 * time.Second):
		waited = true
	}
	a.mu.Unlock() // before t.Fatal: cleanup needs A's lock
	if waited {
		t.Fatal("a send waited for A's replication lock")
	}
}

// Every refusal fails closed: a malformed or misrouted envelope is refused at
// Deliver; a send to the local launch, to no session, with a stale header or
// one the Authorizer refuses is refused; a forged envelope the Authorizer
// refuses closes its session; a closed carrier refuses everything.
func TestCarrierRefusals(t *testing.T) {
	w, n, ac := carried(t, 23, true)
	ca, a, c := n.carriers[roleA], w.nodes[roleA].r, w.nodes[roleC]
	wire := n.readWire("y")
	if err := ca.Deliver(transport.Control, wire); err == nil {
		t.Fatal("an envelope on another class was delivered")
	}
	if err := ca.Deliver(transport.Live, wire[:len(wire)-1]); err == nil {
		t.Fatal("a truncated envelope was delivered")
	}
	if err := n.carriers[roleB].Deliver(transport.Live, wire); !errors.Is(err, ErrNotReady) {
		t.Fatalf("an envelope for another node was delivered: %v", err)
	}
	if err := ca.Data(t.Context(), w.nodes[roleA].launch, nil); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a local delivery was carried: %v", err)
	}
	stale := record.Launch{Node: c.launch.Node, Incarnation: sim.UUID(23, "old")}
	if err := ca.Data(t.Context(), stale, nil); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a send to a stale launch: %v", err)
	}
	h := n.b.header(roleC, roleA)
	h.Session = sim.UUID(23, "older")
	if err := n.carriers[roleC].Control(t.Context(), w.nodes[roleA].launch, record.NormalControl{Header: h, Payload: record.Cancel{}}); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a stale header was sent: %v", err)
	}
	if err := n.send(roleC, roleA, record.RequestReply{Operation: sim.UUID(23, "r"), State: 1}); err == nil || !strings.Contains(err.Error(), "outbound refused") {
		t.Fatalf("C sent a REQUEST_REPLY: %v", err)
	}
	forged := n.forge(ac, roleC, roleA, record.RequestReply{Operation: sim.UUID(23, "r"), State: 1}) // C is no sequencer
	if err := ca.Deliver(transport.Live, forged); err != nil {
		t.Fatal(err)
	}
	n.settle()
	if err := ca.LastError(); err == nil || !strings.Contains(err.Error(), "inbound refused") || a.SessionReady(ac) {
		t.Fatalf("a forged REQUEST_REPLY left the session READY: %v", err)
	}
	if err := ca.Deliver(transport.Live, wire); !errors.Is(err, ErrNotReady) {
		t.Fatalf("an envelope of the closed session was delivered: %v", err)
	}
	_ = ca.Close()
	if err := ca.Data(t.Context(), c.launch, nil); !errors.Is(err, ErrCarrierClosed) {
		t.Fatalf("a closed carrier sent: %v", err)
	}
	if err := ca.Deliver(transport.Live, wire); !errors.Is(err, ErrCarrierClosed) {
		t.Fatalf("a closed carrier delivered: %v", err)
	}
}

// Without a Planner (G-09) A refuses every REQUEST: nothing is sequenced and
// the session closes.
func TestCarrierRequestNeedsPlanner(t *testing.T) {
	w, n, ac := carried(t, 24, false)
	q, p := n.b.claim(roleC, "file")
	q.Document.Internal.Intent = createIntent(p)
	if err := n.send(roleC, roleA, q); err != nil {
		t.Fatal(err)
	}
	n.settle()
	a := w.nodes[roleA].r
	if err := n.carriers[roleA].LastError(); !errors.Is(err, fsapi.Unsupported) || a.SessionReady(ac) {
		t.Fatalf("REQUEST without a planner: %v", err)
	}
	cl, _ := a.roles.closureFor(a.hash)
	if _, ok := cl.published.Newest(); ok {
		t.Fatal("published without a planner")
	}
}

// Open builds the local manifest before it registers the link (y25 review):
// while A's manifest is still being built, no envelope of the session is
// accepted, so a fast peer's manifest cannot meet a session without its
// local half (which would fail its READY and close the session).
func TestCarrierOpenBuildsManifestBeforeRegistering(t *testing.T) {
	w := newSimWorld(t, 25)
	w.install()
	a, c := w.nodes[roleA], w.nodes[roleC]
	carrier, err := NewSessionCarrier(CarrierConfig{Replication: a.r})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = carrier.Close() })
	id := sim.UUID(25, "session")
	conns := map[transport.Class]fsapi.UUID{transport.Control: sim.UUID(25, "c"), transport.Live: sim.UUID(25, "l")}
	descriptor, err := c.r.Authorizer().Advertise()
	if err != nil {
		t.Fatal(err)
	}
	a.deps.mu.Lock() // A's coverage, and so its manifest, blocks
	opened := make(chan error, 1)
	link := &heldLink{conns: conns}
	go func() { opened <- carrier.Open(t.Context(), c.identity(), id, descriptor, link) }()
	deadline := time.Now().Add(100 * time.Millisecond)
	registered := false
	for time.Now().Before(deadline) && !registered {
		carrier.mu.Lock()
		_, registered = carrier.links[c.launch.Node]
		carrier.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	a.deps.mu.Unlock()
	if registered {
		t.Fatal("the link was registered before the local manifest existed")
	}
	if err := <-opened; err != nil {
		t.Fatal(err)
	}
	if link.sends() != 1 {
		t.Fatal("Open did not send exactly its manifest")
	}
}

// heldLink records what is sent and delivers nothing.
type heldLink struct {
	conns map[transport.Class]fsapi.UUID
	mu    sync.Mutex
	sent  [][]byte
}

func (l *heldLink) Connection(class transport.Class) (fsapi.UUID, error) { return l.conns[class], nil }
func (l *heldLink) Send(_ context.Context, _ transport.Class, wire []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sent = append(l.sent, wire)
	return nil
}
func (l *heldLink) sends() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.sent)
}

// Deliver matches every transport identity to the registered session: an
// envelope on another connection, from a stale source incarnation or to
// another destination launch is refused and never dispatched.
func TestCarrierDeliverIdentityChecks(t *testing.T) {
	w, n, ac := carried(t, 26, true)
	ca := n.carriers[roleA]
	good := n.forge(ac, roleC, roleA, record.Cancel{Operation: sim.UUID(26, "op")})
	f, err := transport.DecodeNormalFrame(good, transport.MaxMessage, runtimeCapability)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		mutate func(*transport.Frame)
	}{
		{"other connection", func(f *transport.Frame) { f.Connection = sim.UUID(26, "other-conn") }},
		{"stale source incarnation", func(f *transport.Frame) { f.SourceIncarnation = sim.UUID(26, "old-c") }},
		{"other destination launch", func(f *transport.Frame) { f.DestinationIncarnation = sim.UUID(26, "old-a") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			bad := f
			test.mutate(&bad)
			wire := reframe(t, bad)
			if err := ca.Deliver(transport.Live, wire); err == nil {
				t.Fatal("a misidentified envelope was delivered")
			}
		})
	}
	n.settle()
	if !w.nodes[roleA].r.SessionReady(ac) {
		t.Fatal("a refused envelope reached dispatch and closed the session")
	}
}

// reframe encodes f, rewriting its control header to match the (mutated)
// transport identity, so only the carrier's own identity check can refuse it.
func reframe(t *testing.T, f transport.Frame) []byte {
	t.Helper()
	c, err := record.DecodeControl(f.Body)
	if err != nil {
		t.Fatal(err)
	}
	c.Header.Sender = record.Launch{Node: f.Source, Incarnation: f.SourceIncarnation}
	c.Header.Receiver = record.Launch{Node: f.Destination, Incarnation: f.DestinationIncarnation}
	if f.Body, err = record.EncodeControl(c); err != nil {
		t.Fatal(err)
	}
	wire, err := transport.EncodeNormalFrame(f, transport.MaxMessage, runtimeCapability)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}
