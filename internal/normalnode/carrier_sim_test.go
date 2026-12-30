package normalnode

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// memNet joins the carriers of the three nodes. A link holds its frames
// until both sides registered the session (as a socket's reader starts after
// Open), then delivers each one straight into the peer's Deliver. It carries
// the G-09 glue the role sim uses: O's claim is bound to the granted intent
// before the grant is delivered, and O's own REQUEST for a claim the test
// already sent is dropped.
type memNet struct {
	b        *roleBus
	carriers [roles]*SessionCarrier
	plans    map[record.UUID]Planning

	bindMu    sync.Mutex // serializes the bus's claim map
	mu        sync.Mutex
	requested map[record.UUID]bool
	replies   []record.NormalControl
	sent      []transport.Frame // every envelope, decoded
	wires     []sentWire        // every envelope as sent
	links     map[fsapi.UUID][2]*memLink
	holdReady bool           // keeps every READY of C in readies
	readies   []func() error // each delivers one
	// ends says that the session may end while open still delivers what was held. The
	// side that ended it refuses the rest (ErrNotReady), which is right then and fatal
	// in every other test.
	ends bool
	// closed says that a promise has closed the authority at one end while open runs, which may refuse it then; or nil.
	closed func() bool
	// The four hooks are set and cleared by tests while carriers send. So they are
	// no plain fields: "net.lose = f" does not compile; write net.lose.set(f), and
	// net.lose.set(nil) to clear it.
	//
	// lose, when set, sees every envelope before it is delivered; true loses it
	// (client_sim_test.go). It is called without a lock of memNet.
	lose hook[func(transport.Frame) bool]
	// sending, when set, runs after an envelope was delivered and before its
	// Send returns, with the sender's context.
	sending hook[func(context.Context, transport.Frame)]
	// refuse, when set, sees every envelope first; its error is the Send's.
	refuse hook[func(transport.Frame) error]
	// hang, when set, tells which envelope's Send waits until its context ends.
	hang hook[func(transport.Frame) bool]
}

// hook is a function that a test sets while others call it: both go through one
// atomic pointer, so that neither sees the other's write half done. A send that
// has read the hook goes on with what it read.
type hook[F any] struct{ f atomic.Pointer[F] }

// set puts f in place; nil clears the hook.
func (h *hook[F]) set(f F) { h.f.Store(&f) }

// get returns the hook of this moment, nil if there is none.
func (h *hook[F]) get() (f F) {
	if p := h.f.Load(); p != nil {
		f = *p
	}
	return f
}

type sentWire struct {
	to    int
	class transport.Class
	wire  []byte
	frame transport.Frame
}

type memLink struct {
	net      *memNet
	from, to int
	conns    map[transport.Class]fsapi.UUID

	mu      sync.Mutex // orders delivery on this link
	live    bool
	pending []func() error
	// lag holds each DATA frame back until the next control-class envelope was
	// delivered: every class has a socket of its own.
	lag  bool
	late func() error
}

func (l *memLink) Connection(class transport.Class) (fsapi.UUID, error) {
	return l.conns[class], nil
}

func (l *memLink) Send(ctx context.Context, class transport.Class, wire []byte) error {
	f, err := transport.DecodeNormalFrame(wire, transport.MaxMessage, l.net.carriers[l.from].capability())
	if err != nil {
		return err
	}
	if refuse := l.net.refuse.get(); refuse != nil {
		if err := refuse(f); err != nil {
			return err
		}
	}
	if hang := l.net.hang.get(); hang != nil && hang(f) {
		<-ctx.Done()
		return ctx.Err()
	}
	if sending := l.net.sending.get(); sending != nil {
		defer sending(ctx, f)
	}
	lose := l.net.lose.get()
	if l.net.drop(f) || lose != nil && lose(f) {
		return nil
	}
	l.net.mu.Lock()
	l.net.wires = append(l.net.wires, sentWire{l.to, class, wire, f})
	l.net.mu.Unlock()
	deliver := func() error {
		if err := l.net.glue(l.to, f); err != nil {
			return err
		}
		return l.net.carriers[l.to].Deliver(class, wire)
	}
	if c, err := record.DecodeControl(f.Body); err == nil && l.from == roleC && l.net.holdReady {
		if _, ready := c.Payload.(record.SessionReady); ready {
			l.net.mu.Lock()
			defer l.net.mu.Unlock()
			l.net.readies = append(l.net.readies, deliver)
			return nil
		}
	}
	l.mu.Lock() // held across delivery: one link delivers in send order
	defer l.mu.Unlock()
	if !l.live {
		l.pending = append(l.pending, deliver)
		return nil
	}
	if l.lag && f.Kind == transport.Data {
		l.late = deliver
		return nil
	}
	late := l.late
	if class != transport.Control || late == nil {
		return deliver()
	}
	l.late = nil
	return errors.Join(deliver(), late())
}

// lagging makes DATA from x to y arrive behind the control envelope that
// follows it.
func (n *memNet) lagging(id fsapi.UUID, x int) {
	for _, l := range n.links[id] {
		if l.from == x {
			l.mu.Lock()
			l.lag = true
			l.mu.Unlock()
		}
	}
}

// start delivers the held frames and every later one directly.
func (l *memLink) start() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, d := range l.pending {
		if err := d(); err != nil {
			return err
		}
	}
	l.pending, l.live = nil, true
	return nil
}

// drop records each envelope and drops O's REQUEST for a claim already sent.
func (n *memNet) drop(f transport.Frame) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, f)
	if f.Kind != transport.NormalControl {
		return false
	}
	c, err := record.DecodeControl(f.Body)
	if err != nil {
		return false
	}
	q, ok := c.Payload.(record.Request)
	if !ok {
		return false
	}
	seen := n.requested[q.Operation]
	n.requested[q.Operation] = true
	return seen
}

// glue binds O's claim to the granted intent before a grant reaches O.
func (n *memNet) glue(to int, f transport.Frame) error {
	if f.Kind != transport.Data {
		return nil
	}
	if ref, err := record.NormalReference(f.Body); err != nil || ref.Kind != record.NormalGrantKind {
		return nil
	}
	n.bindMu.Lock() // not n.mu: binding sends O's REQUEST through drop
	defer n.bindMu.Unlock()
	if err := n.b.bind(to, f.Body); !errors.Is(err, errNoClaim) {
		return err
	}
	return nil // of the client path, which submits itself: the origin judges the grant
}

func (n *memNet) observe(c record.NormalControl) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.replies = append(n.replies, c)
}

func (n *memNet) plan(_ context.Context, c record.NormalControl) (Planning, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	p, ok := n.plans[c.Payload.(record.Request).Operation]
	if !ok {
		return Planning{}, fmt.Errorf("no planning input: %w", fsapi.Unsupported)
	}
	return p, nil
}

// newCarrierWorld is the role world with a SessionCarrier on every node.
func newCarrierWorld(t *testing.T, seed uint64, planner bool) (*simWorld, *memNet) {
	t.Helper()
	return newCarrierWorldWith(t, seed, planner, func(int, *RoleConfig) {})
}

// newCarrierWorldWith is newCarrierWorld with each role's configuration
// edited before it is attached.
func newCarrierWorldWith(t *testing.T, seed uint64, planner bool, edit func(role int, c *RoleConfig)) (*simWorld, *memNet) {
	t.Helper()
	w := newSimWorld(t, seed)
	w.view = sim.UUID(seed, "namespace-view")
	b := &roleBus{w: w, sessions: map[[2]int]fsapi.UUID{}, claims: map[record.UUID]record.Request{}, sent: map[uint16][]byte{}}
	n := &memNet{b: b, plans: map[record.UUID]Planning{}, requested: map[record.UUID]bool{}, links: map[fsapi.UUID][2]*memLink{}}
	for i, node := range w.nodes {
		r, err := NewReplication(node.launch, nil)
		if err != nil {
			t.Fatal(err)
		}
		cfg := CarrierConfig{Replication: r, Observe: n.observe}
		if planner {
			cfg.Planner = n.plan
		}
		if n.carriers[i], err = NewSessionCarrier(cfg); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.carriers[i].Close() })
		disk, err := vfs.NewSimulator(vfs.Config{})
		if err != nil {
			t.Fatal(err)
		}
		rc := RoleConfig{Committed: StoreBaseline{Store: roleStore(t, w.authority), Exclusive: new(sync.Mutex), Limits: storeLimits, MaxBytes: 1 << 20}, Trust: allowChecks{},
			Journals: SegmentJournals{Backend: disk}, Carrier: n.carriers[i], Journal: sim.UUID(seed, fmt.Sprintf("journal/%d", i)), PermissionView: w.view, Budget: viewBudget(t),
			Limits: simLimits}
		edit(i, &rc)
		if err := r.AttachRoles(rc); err != nil {
			t.Fatal(err)
		}
		node.r = r
	}
	return w, n
}

// open opens a session between x and y through both carriers and starts
// delivery once both sides registered it.
func (n *memNet) open(x, y int) fsapi.UUID {
	w := n.b.w
	allSaidTheMark(w.nodes[roleA].r)
	w.sessions++
	id := sim.UUID(w.seed, fmt.Sprintf("session/%d", w.sessions))
	conns := map[transport.Class]fsapi.UUID{transport.Control: sim.UUID(w.seed, fmt.Sprintf("conn/%d/c", w.sessions)), transport.Live: sim.UUID(w.seed, fmt.Sprintf("conn/%d/l", w.sessions))}
	links := [2]*memLink{{net: n, from: x, to: y, conns: conns}, {net: n, from: y, to: x, conns: conns}}
	n.links[id] = links
	refused := func(err error) bool { return err != nil && n.closed != nil && n.closed() }
	for i, p := range [][2]int{{x, y}, {y, x}} {
		descriptor, err := w.nodes[p[1]].r.Authorizer().Advertise()
		if err == nil {
			err = n.carriers[p[0]].Open(w.t.Context(), w.nodes[p[1]].identity(), id, descriptor, links[i])
		}
		if refused(err) {
			n.settle()
			return id
		}
		if err != nil {
			w.t.Fatalf("open: %v", err)
		}
	}
	for _, l := range links {
		if err := l.start(); err != nil {
			if refused(err) {
				break
			}
			if n.ends && errors.Is(err, ErrNotReady) && (!w.nodes[x].r.SessionReady(id) || !w.nodes[y].r.SessionReady(id)) {
				break // the connection is gone: what is still held goes nowhere
			}
			for i, c := range n.carriers {
				w.t.Logf("carrier %d: %v", i, c.LastError())
			}
			w.t.Fatal(err)
		}
	}
	n.b.sessions[[2]int{min(x, y), max(x, y)}] = id
	n.settle()
	return id
}

// settle waits until every carrier's inbox is empty and its worker idle,
// twice in a row.
func (n *memNet) settle() {
	deadline := time.Now().Add(gcWait)
	for quiet := 0; quiet < 2; {
		if time.Now().After(deadline) {
			stacks := make([]byte, 4<<20)
			n.b.w.t.Fatalf("carriers did not settle:\n%s", stacks[:runtime.Stack(stacks, true)])
		}
		quiet++
		for _, c := range n.carriers {
			if !c.Settled() {
				quiet = 0
			}
		}
		time.Sleep(time.Millisecond)
	}
}

// send sends a control body from x to y through x's carrier.
func (n *memNet) send(x, y int, payload any) error {
	b := n.b
	return n.carriers[x].Control(b.w.t.Context(), b.w.nodes[y].launch, record.NormalControl{Header: b.header(x, y), Payload: payload})
}

// Three nodes whose every manifest, READY, REQUEST, grant, fragment,
// acceptance, choice, DURABLE, result, selection, PUBLISHED, reply and read
// travels as an exact normal 3.0 envelope through the SessionCarrier, checked
// by the Authorizer on both sides and dispatched asynchronously: sessions
// reach READY from role-state manifests, C's create publishes through the
// real Machine, recipient and origin, and C's read is answered from A's
// committed view at that cut (G-01, task y25).
func TestCarrierThreeNodes(t *testing.T) {
	for seed := uint64(1); seed <= 4; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { runCarrier(t, seed, false) })
	}
}

// 9b5: DURABLE goes on the control socket and may overtake the DATA it names on
// the live one (Transport.md, "Ordering"). Before, A closed the session, and
// the origin stayed gated until the next install.
func TestCarrierDurableOvertakesItsFrame(t *testing.T) { runCarrier(t, 5, true) }

// 9b5: a live message may overtake the sender's READY, which goes on the control
// socket. It waits for that READY; before, it closed the session, and with it
// gated the receiver's origin. Without this node's own READY no peer can be
// READY, so that message is still refused.
func TestCarrierLiveOvertakesReady(t *testing.T) {
	for _, sent := range []bool{true, false} {
		w, n := newCarrierWorld(t, 27, true)
		w.install()
		n.open(roleA, roleB)
		n.holdReady = true // C's
		ac := n.open(roleA, roleC)
		a := w.nodes[roleA].r
		if a.SessionReady(ac) || len(n.readies) != 1 || !w.nodes[roleC].r.SessionReady(ac) {
			t.Fatal("C's READY did not stay behind")
		}
		if !sent {
			a.mu.Lock()
			a.sessions[ac].sentReady = false
			a.mu.Unlock()
		}
		q, p := n.b.claim(roleC, "file")
		n.mu.Lock()
		n.plans[q.Operation] = p
		n.mu.Unlock()
		q.Document.Internal.Intent = createIntent(p)
		if err := n.send(roleC, roleA, q); err != nil {
			t.Fatal(err)
		}
		n.settle()
		f := n.wires[len(n.wires)-1].frame // the transport checks it first (Conn.readLoop)
		check := func(f transport.Frame) error {
			return endpointAuthorizer{a}.Check(w.nodes[roleC].identity(), f, transport.Incoming)
		}
		if err := check(f); sent && err != nil {
			t.Fatalf("the endpoint refused what the carrier holds: %v", err)
		}
		f.SourceIncarnation = sim.UUID(27, "old-c")
		if check(f) == nil {
			t.Fatal("a stale launch passed the endpoint")
		}
		cl, err := a.roles.closureFor(a.hash)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := cl.published.Newest(); ok {
			t.Fatal("handled before READY")
		}
		if !sent {
			if n.carriers[roleA].LastError() == nil {
				t.Fatal("a live message without this node's READY was not refused")
			}
			continue
		}
		if err := n.carriers[roleA].LastError(); err != nil {
			t.Fatal(err)
		}
		if err := n.readies[0](); err != nil {
			t.Fatal(err)
		}
		n.settle()
		if cut, ok := cl.published.Newest(); !ok || cut.Slot.Serial != 1 || !a.SessionReady(ac) {
			t.Fatalf("not published after READY: %+v, %v", cut, n.carriers[roleA].LastError())
		}
	}
}

func runCarrier(t *testing.T, seed uint64, overtake bool) {
	w, n := newCarrierWorld(t, seed, true)
	w.install()
	ab, ac := n.open(roleA, roleB), n.open(roleA, roleC)
	if overtake {
		n.lagging(ac, roleC)
	}
	for _, i := range []int{roleA, roleB, roleC} {
		w.wantReady(i, true)
	}
	if !w.nodes[roleA].r.SessionReady(ab) || !w.nodes[roleC].r.SessionReady(ac) {
		t.Fatal("a carried session is not READY")
	}
	q, p := n.b.claim(roleC, "file")
	n.mu.Lock() // plan reads plans under n.mu on the carrier's worker (x55)
	n.plans[q.Operation] = p
	n.mu.Unlock()
	q.Document.Internal.Intent = createIntent(p) // the wire needs one (G-09)
	if err := n.send(roleC, roleA, q); err != nil {
		t.Fatal(err)
	}
	n.settle()
	for i, c := range n.carriers {
		if err := c.LastError(); err != nil {
			t.Fatalf("carrier %d refused: %v", i, err)
		}
	}
	a := w.nodes[roleA].r
	cl, _ := a.roles.closureFor(a.hash)
	if cut, ok := cl.published.Newest(); !ok || cut.Slot.Serial != 1 {
		t.Fatalf("not published through the carrier: %+v", cut)
	}
	n.b.wantResolved()
	n.wantRead(p)
	n.wantEnvelopes()
}

// createIntent is an encodable create intent for C's claim; A plans the
// granted intent itself (G-09), and O binds its claim to that.
func createIntent(p Planning) record.Intent {
	c := p.Command
	object := record.ObjectID{Home: p.Allocation.Home, Allocation: p.Allocation.Allocation}
	return record.Intent{Kind: 1, Arguments: record.Create{Parent: record.ObjectID{Home: c.Parent.Home, Allocation: c.Parent.Allocation}, Name: c.Name, Object: object, Exclusive: true, RequestedMode: 0o644}}
}

// wantRead: C's READ_REQUEST travels to A and A's reply, answered from its
// committed view at the published cut, back to C's Observe.
func (n *memNet) wantRead(p Planning) {
	w := n.b.w
	v := w.authority.Volumes[0].Volume
	name := "file"
	read := record.ReadRequest{Kind: 1, Read: sim.UUID(w.seed, "read/carried"), Volume: v, View: w.view, Object: record.ObjectID{Home: v, Allocation: sim.UUID(1, "root")}, Name: &name,
		Credentials: record.Credentials{UID: roleOwner.UID, GID: roleOwner.GID}}
	if err := n.send(roleC, roleA, read); err != nil {
		w.t.Fatal(err)
	}
	n.settle()
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, c := range n.replies {
		if r, ok := c.Payload.(record.ReadReply); ok && r.Read == read.Read && r.Cut.Slot.Serial == 1 && r.Object != nil && r.Object.Allocation == p.Allocation.Allocation {
			return
		}
	}
	w.t.Fatalf("C observed no read reply at the published cut: %d replies", len(n.replies))
}

// wantEnvelopes: every carried frame names its session, the closure as
// binding and the class its kind requires.
func (n *memNet) wantEnvelopes() {
	n.mu.Lock()
	defer n.mu.Unlock()
	closure := n.b.w.authority.Closure
	kinds := map[transport.Kind]int{}
	for _, f := range n.sent {
		kinds[f.Kind]++
		if f.Binding != closure || !f.Session.Valid() || f.Kind == transport.Data && f.Class != transport.Live {
			n.b.w.t.Fatalf("envelope %+v", f)
		}
		if f.Kind == transport.NormalControl {
			c, err := record.DecodeControl(f.Body)
			if err != nil || f.Class != controlClass(c.Payload) || c.Header.Session != f.Session {
				n.b.w.t.Fatalf("control envelope %+v: %v", f, err)
			}
		}
	}
	if kinds[transport.NormalControl] == 0 || kinds[transport.Data] == 0 {
		n.b.w.t.Fatalf("carried kinds %v", kinds)
	}
}
