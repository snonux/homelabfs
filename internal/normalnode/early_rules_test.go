package normalnode

// Rules of the early DURABLE and the early live message (task 9b5) that the
// review of round 2 could undo without a failure, and their ends: install,
// close, no authority, a replay.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

type planLog struct {
	mu   sync.Mutex
	seen []record.UUID
}

func (p *planLog) list() []record.UUID {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.seen)
}

// heldWorld is a world whose session A-C waits at A for C's READY.
func heldWorld(t *testing.T, seed uint64) (*simWorld, *memNet, *planLog, fsapi.UUID) {
	t.Helper()
	w, n := newCarrierWorld(t, seed, true)
	p := &planLog{}
	n.carriers[roleA].planner = func(ctx context.Context, c record.NormalControl) (Planning, error) {
		p.mu.Lock()
		p.seen = append(p.seen, c.Payload.(record.Request).Operation)
		p.mu.Unlock()
		return n.plan(ctx, c)
	}
	w.install()
	n.open(roleA, roleB)
	n.holdReady = true
	return w, n, p, n.open(roleA, roleC)
}

func (n *memNet) requestFromC(t *testing.T, name string) record.UUID {
	t.Helper()
	q, p := n.b.claim(roleC, name)
	n.mu.Lock()
	n.plans[q.Operation] = p
	n.mu.Unlock()
	q.Document.Internal.Intent = createIntent(p)
	if err := n.send(roleC, roleA, q); err != nil {
		t.Fatal(err)
	}
	return q.Operation
}

func TestEarlyLiveKeepsItsOrder(t *testing.T) {
	_, n, p, _ := heldWorld(t, 41)
	var want []record.UUID
	for i := range 5 {
		want = append(want, n.requestFromC(t, fmt.Sprint("f", i)))
	}
	n.settle()
	if got := p.list(); len(got) != 0 {
		t.Fatalf("handled before READY: %v", got)
	}
	if err := n.readies[0](); err != nil {
		t.Fatal(err)
	}
	want = append(want, n.requestFromC(t, "behind"))
	n.settle()
	if got := p.list(); !slices.Equal(got, want) {
		t.Fatalf("order\n%v\nwant\n%v (%v)", got, want, n.carriers[roleA].LastError())
	}
}

// What the Authorizer refuses closes the session after READY, and nothing
// behind it is handled.
func TestEarlyLiveIsChecked(t *testing.T) {
	w, n, p, ac := heldWorld(t, 42)
	forged := n.forge(ac, roleC, roleA, record.RequestReply{Operation: sim.UUID(42, "r"), State: 1})
	if err := n.carriers[roleA].Deliver(transport.Live, forged); err != nil {
		t.Fatal(err)
	}
	n.settle()
	n.requestFromC(t, "behind")
	n.settle()
	if err := n.carriers[roleA].LastError(); err != nil {
		t.Fatal(err)
	}
	if err := n.readies[0](); err != nil {
		t.Fatal(err)
	}
	n.settle()
	if err := n.carriers[roleA].LastError(); err == nil || !strings.Contains(err.Error(), "inbound refused") || w.nodes[roleA].r.SessionReady(ac) || len(p.list()) != 0 {
		t.Fatalf("%v, handled %v", err, p.list())
	}
}

// An install while messages wait: none is handled, on the old or new session.
func TestEarlyLiveInstall(t *testing.T) {
	w, n, p, _ := heldWorld(t, 43)
	for i := range 3 {
		n.requestFromC(t, fmt.Sprint("f", i))
	}
	wire := n.readWire("r")
	n.settle()
	a := w.nodes[roleA].r
	sent := len(n.replies)
	if err := a.Install(w.authority); err != nil {
		t.Fatal(err)
	}
	if err := n.readies[0](); err == nil {
		t.Fatal("the READY of the old session was taken")
	}
	if err := n.carriers[roleA].Deliver(transport.Live, wire); err == nil {
		t.Fatal("a message of the old session was taken")
	}
	n.settle()
	n.holdReady = false
	n.open(roleA, roleB)
	id := n.open(roleA, roleC)
	if !a.SessionReady(id) || len(p.list()) != 0 || len(n.replies) != sent {
		t.Fatalf("ready %v, handled %v, replies %d", a.SessionReady(id), p.list(), len(n.replies)-sent)
	}
}

// The endpoint lets nothing wait without an authority.
func TestEarlyLiveNeedsAnAuthority(t *testing.T) {
	w, n, p, ac := heldWorld(t, 44)
	n.requestFromC(t, "f")
	n.settle()
	a := w.nodes[roleA].r
	f := n.wires[len(n.wires)-1].frame
	c := w.nodes[roleC].identity()
	if !a.auth.AwaitsReady(c, f) {
		t.Fatal("does not wait")
	}
	foreign := w.nodes[roleB].identity()
	if a.auth.AwaitsReady(foreign, f) {
		t.Fatal("waits for another peer")
	}
	g := f
	g.Session = sim.UUID(44, "none")
	if a.auth.AwaitsReady(c, g) {
		t.Fatal("waits on no session")
	}
	g = f
	g.Class = transport.Control
	if a.auth.AwaitsReady(c, g) {
		t.Fatal("a control-class message waits")
	}
	a.auth.Uninstall()
	if a.auth.AwaitsReady(c, f) || (endpointAuthorizer{a}).Check(c, f, transport.Incoming) == nil {
		t.Fatal("waits without an authority")
	}
	_ = n.readies[0]()
	n.settle()
	if len(p.list()) != 0 || a.SessionReady(ac) {
		t.Fatal("handled without an authority")
	}
}

func TestEarlyLiveClose(t *testing.T) {
	for _, first := range []string{"carrier", "replication"} {
		w, n, p, _ := heldWorld(t, 45)
		wire := n.readWire("x")
		for range maxEarlyLive - 1 {
			if err := n.carriers[roleA].Deliver(transport.Live, wire); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan error, 1)
		go func() {
			if first == "carrier" {
				done <- errors.Join(n.carriers[roleA].Close(), w.nodes[roleA].r.Close())
			} else {
				done <- errors.Join(w.nodes[roleA].r.Close(), n.carriers[roleA].Close())
			}
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(gcWait): // what is at fault here never ends, so only a loaded machine felt a shorter wait
			t.Fatal("close hangs")
		}
		select {
		case <-n.carriers[roleA].done:
		default:
			t.Fatal("the worker stayed")
		}
		if len(p.list()) != 0 {
			t.Fatal("handled at the close")
		}
	}
}

// 64 DURABLE without a frame wait, the 65th closes the session; the origin of a
// frame that never comes gets nothing accepted.
func TestEarlyDurableIsBoundedOnTheSession(t *testing.T) {
	w, n, ac := carried(t, 46, true)
	a := w.nodes[roleA].r
	stream := originStream(w.authority, w.nodes[roleC].launch.Node, sim.UUID(46, "journal/2"))
	sent := len(n.sent)
	for i := range uint64(maxEarlyDurable + 1) {
		d := record.Durable{Stream: stream, Through: i + 1, Last: record.NormalRef{Stream: stream, Sequence: i + 1, Creator: w.nodes[roleC].launch, Kind: record.NormalChoiceKind, SHA256: record.Hash{1}}}
		if err := n.carriers[roleA].Deliver(transport.Control, n.forge(ac, roleC, roleA, d)); err != nil {
			t.Fatal(err)
		}
		n.settle()
		if ready := a.SessionReady(ac); ready != (i < maxEarlyDurable) {
			t.Fatalf("after %d: READY %v, %v", i+1, ready, n.carriers[roleA].LastError())
		}
	}
	if err := n.carriers[roleA].LastError(); !errors.Is(err, fsapi.Invalid) {
		t.Fatal(err)
	}
	if len(n.sent) != sent {
		t.Fatalf("A answered %d messages", len(n.sent)-sent)
	}
	if cl, err := a.roles.closureFor(a.hash); err != nil || len(cl.early.node) != 0 {
		t.Fatalf("they wait after their session: %v", err)
	}
}

// A DURABLE for a frame of another creator, stream or kind never waits.
func TestEarlyDurableForeign(t *testing.T) {
	for name, edit := range map[string]func(*simWorld, *record.Durable){
		"creator": func(w *simWorld, d *record.Durable) { d.Last.Creator = w.nodes[roleB].launch },
		"origin":  func(w *simWorld, d *record.Durable) { d.Last.Stream.Origin = w.nodes[roleB].launch.Node },
		"kind":    func(_ *simWorld, d *record.Durable) { d.Last.Kind = record.NormalGrantKind },
	} {
		t.Run(name, func(t *testing.T) {
			w, _, ac := carried(t, 47, true)
			a := w.nodes[roleA].r
			cl, err := a.roles.closureFor(a.hash)
			if err != nil {
				t.Fatal(err)
			}
			stream := originStream(w.authority, w.nodes[roleC].launch.Node, sim.UUID(47, "journal/2"))
			d := record.Durable{Stream: stream, Through: 1, Last: record.NormalRef{Stream: stream, Sequence: 1, Creator: w.nodes[roleC].launch, Kind: record.NormalChoiceKind, SHA256: record.Hash{1}}}
			edit(w, &d)
			h := record.ControlHeader{Sender: w.nodes[roleC].launch, Session: ac}
			if err := cl.durable(t.Context(), h, d); err == nil || len(cl.early.node) != 0 {
				t.Fatalf("%v, %d wait", err, len(cl.early.node))
			}
		})
	}
}

// One DURABLE that overtook its frame is applied once, whatever repeats.
func TestEarlyDurableOnce(t *testing.T) {
	w, n, ac := carried(t, 48, true)
	n.lagging(ac, roleC)
	n.requestFromC(t, "file")
	n.settle()
	a := w.nodes[roleA].r
	cl, _ := a.roles.closureFor(a.hash)
	cut, ok := cl.published.Newest()
	if !ok || cut.Slot.Serial != 1 {
		t.Fatalf("%+v %v", cut, n.carriers[roleA].LastError())
	}
	next := cl.serial.Next()
	left := 0
	for _, s := range cl.early.node {
		left += len(s.waiting)
	}
	if left != 0 {
		t.Fatalf("%d still wait", left)
	}
	n.mu.Lock()
	wires := slices.Clone(n.wires)
	n.mu.Unlock()
	for _, sw := range wires { // C's DATA and DURABLE again
		if sw.frame.Source != w.nodes[roleC].launch.Node {
			continue
		}
		class := sw.frame.Class
		if c, err := record.DecodeControl(sw.frame.Body); err == nil {
			if _, durable := c.Payload.(record.Durable); !durable {
				continue
			}
		}
		if err := n.carriers[roleA].Deliver(class, sw.wire); err != nil {
			break // the first repeat closed the session
		}
		n.settle()
	}
	again, _ := cl.published.Newest()
	if again != cut || cl.serial.Next() != next {
		t.Fatalf("%+v, then %+v; next %d, then %d", cut, again, next, cl.serial.Next())
	}
}

// What waited ends with its session: it is not kept, and a session with the same
// ID, which the peer may choose, does not find it.
func TestEarlyLiveEndsWithItsSession(t *testing.T) {
	w, n, p, ac := heldWorld(t, 49)
	n.requestFromC(t, "old")
	n.settle()
	a := n.carriers[roleA]
	if len(a.early[ac]) != 1 {
		t.Fatalf("%d messages wait", len(a.early[ac]))
	}
	old := a.early[ac][0]
	for _, i := range []int{roleA, roleC} {
		w.nodes[i].r.CloseSession(ac)
	}
	if len(a.early) != 0 {
		t.Fatal("kept after its session")
	}
	n.holdReady = false
	conns := map[transport.Class]fsapi.UUID{transport.Control: sim.UUID(49, "again/c"), transport.Live: sim.UUID(49, "again/l")}
	links := [2]*memLink{{net: n, from: roleA, to: roleC, conns: conns}, {net: n, from: roleC, to: roleA, conns: conns}}
	for i, x := range [][2]int{{roleA, roleC}, {roleC, roleA}} {
		d, err := w.nodes[x[1]].r.Authorizer().Advertise()
		if err != nil {
			t.Fatal(err)
		}
		if err := n.carriers[x[0]].Open(t.Context(), w.nodes[x[1]].identity(), ac, d, links[i]); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range links {
		if err := l.start(); err != nil {
			t.Fatal(err)
		}
	}
	n.settle()
	if got := p.list(); len(got) != 0 || len(a.early) != 0 {
		t.Fatalf("the second session handled %v of the first; %d sessions wait", got, len(a.early))
	}
	// One that the worker had already taken from the inbox when its session
	// ended: neither held nor handled on the second.
	if !w.nodes[roleA].r.SessionReady(ac) {
		t.Fatal("the second session is not READY")
	}
	if held, err := a.hold(old), a.dispatch(t.Context(), old); !held || err != nil || len(p.list()) != 0 || len(a.early) != 0 {
		t.Fatalf("%v %v, handled %v, %d sessions wait", held, err, p.list(), len(a.early))
	}
	n.requestFromC(t, "new")
	n.settle()
	if len(p.list()) != 1 {
		t.Fatalf("the second session does not work: %v", a.LastError())
	}
}
