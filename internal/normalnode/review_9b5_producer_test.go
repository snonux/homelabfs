package normalnode

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
)

// The loop beside the captures of a barrier. Both note that they began to write, and
// only the authority lease keeps them apart (run with -race).
func TestReviewLoopBesideBarrierCaptures(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	o := c.p.o
	o.Interval = 50 * time.Microsecond
	p, err := newCheckpointer(c.a, o)
	if err != nil {
		t.Fatal(err)
	}
	go p.run(p.ctx)
	capture := checkpointCapturer{p, c.in.Generation}
	for range 40 {
		if err := c.gate.Close(t.Context(), c.id); err != nil {
			t.Fatal(err)
		}
		got, err := capture.Capture(t.Context(), c.id)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Microsecond) // HELD: the storage snapshots
		if err := p.leased(t.Context(), func(ctx context.Context) error {
			if cur, ok, err := p.store.Current(); err != nil || !ok || cur.Digest != got.Checkpoint {
				return errors.Join(errors.New("the current checkpoint is not the set's"), err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := c.gate.Open(t.Context(), c.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
}

// reviewTape is C's carrier, and keeps everything that C ever sent to A.
type reviewTape struct {
	carrier
	said *[]func(a *Replication) error
}

func (c reviewTape) Data(ctx context.Context, to record.Launch, frame []byte) error {
	f := append([]byte(nil), frame...)
	*c.said = append(*c.said, func(a *Replication) error { return a.Data(context.Background(), c.b.header(roleC, roleA), f) })
	return c.carrier.Data(ctx, to, frame)
}

func (c reviewTape) Control(ctx context.Context, to record.Launch, m record.NormalControl) error {
	if _, ok := m.Payload.(record.Request); !ok {
		*c.said = append(*c.said, func(a *Replication) error { return a.Control(context.Background(), m) })
	}
	return c.carrier.Control(ctx, to, m)
}

// reviewClaim is C's create of name with the intent that an exact A compares.
func reviewClaim(g *gateWorld, name string) (record.Request, Planning) {
	q, p := g.claim(roleC, name)
	q.Document.Internal.Intent = record.Intent{Kind: 1, Arguments: record.Create{Parent: p.Command.Parent, Name: name, Object: p.Allocation, Exclusive: true, RequestedMode: p.Command.Mode}}
	return q, p
}

func reviewCreated(g *gateWorld, name string) {
	g.w.t.Helper()
	q, p := reviewClaim(g, name)
	e, err := g.a.Request(g.w.t.Context(), record.NormalControl{Header: g.header(roleC, roleA), Payload: q}, p)
	if err != nil || e.Kind == sequencer.Denied || len(g.replies) != 0 {
		g.w.t.Fatalf("%s: %+v, %v, replies %+v", name, e, err, g.replies)
	}
	g.settle()
}

// What the origins of the snapshot planner may say again, and what A does for them beside
// its steps, moves neither the cut nor A's stream behind a closed and drained gate, and
// takes nothing in: every frame and DURABLE of every slot a second time, CANCEL of a
// published and of an unknown operation, a look at the holder, and the end of a session.
func TestReviewResumesBehindTheClosedGate(t *testing.T) {
	var said []func(*Replication) error
	w, b := newRoleWorldWith(t, 1, func(role int, c *RoleConfig) {
		c.snapshotRequests = true
		if role == roleC {
			c.Carrier = reviewTape{c.Carrier.(carrier), &said}
		}
	})
	g := &gateWorld{roleBus: b, a: w.nodes[roleA].r}
	g.a.attachSnapshotGate(nil, nil)
	w.install()
	b.connectAll()
	in, _ := g.a.SnapshotInstalled()
	g.in, g.gate, g.id = in, g.a.SnapshotGate(in.Generation), in.Authority.Closure
	g.a.AdmitSnapshots(in.Generation)
	for _, name := range []string{"one", "two", "three"} {
		reviewCreated(g, name)
	}
	if len(said) < 9 {
		t.Fatalf("C said %d things in three writes", len(said))
	}
	if err := g.gate.Close(t.Context(), g.id); err != nil {
		t.Fatal(err)
	}
	cl, err := g.a.roles.closureFor(g.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	cut, _ := cl.published.Newest()
	next := cl.serial.Next()
	same := func(why string) {
		t.Helper()
		if now, ok := cl.published.Newest(); !ok || now != cut || cl.serial.Next() != next || !cl.machine.Quiescent() {
			t.Fatalf("after %s: slot %d, was %d; next frame %d, was %d; quiescent %v", why, now.Slot.Serial, cut.Slot.Serial, cl.serial.Next(), next, cl.machine.Quiescent())
		}
		if _, err := g.a.SnapshotCut(t.Context(), in.Generation, g.id); err != nil {
			t.Fatalf("after %s: no cut: %v", why, err)
		}
	}
	for i, again := range append([]func(*Replication) error(nil), said...) {
		if err := again(g.a); err != nil {
			t.Logf("repeat %d: %v", i, err) // the session ends then, and nothing else
		}
		same("a repeat")
	}
	g.settle() // C takes A's second answers
	same("C took the answers")
	for _, op := range []string{"op/two", "op/nobody"} {
		m := record.NormalControl{Header: g.header(roleC, roleA), Payload: record.Cancel{Operation: sim.UUID(w.seed, op)}}
		if err := g.a.Control(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		same("CANCEL")
	}
	g.settle()
	if err := cl.checkHolder(time.Now, 0); err != nil {
		t.Fatal(err)
	}
	same("a look at the holder")
	g.a.CloseSession(g.sessions[[2]int{roleA, roleC}])
	same("the end of C's session")
	if err := cl.checkHolder(time.Now, 0); err != nil {
		t.Fatal(err)
	}
	same("the look after it")
}

// A request that waits in A's queue when the gate closes and whose session then ends is
// taken back by the drain, not granted to a node that is gone.
func TestReviewDrainTakesBackAnEndedSession(t *testing.T) {
	w, b := newRoleWorldWith(t, 1, func(_ int, c *RoleConfig) { c.snapshotRequests = true })
	g := &gateWorld{roleBus: b, a: w.nodes[roleA].r}
	g.a.attachSnapshotGate(nil, nil)
	w.install()
	b.connectAll()
	in, _ := g.a.SnapshotInstalled()
	g.in, g.gate, g.id = in, g.a.SnapshotGate(in.Generation), in.Authority.Closure
	g.a.AdmitSnapshots(in.Generation)
	reviewCreated(g, "one")
	cl, err := g.a.roles.closureFor(g.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	session := g.sessions[[2]int{roleA, roleC}]
	q, p := reviewClaim(g, "queued")
	cl.serial.mu.Lock() // a step of A runs
	entered := make(chan error, 1)
	leaveStep(t, g.gate, g.id) // the gate is closed, its drain step waits
	go func() { g.a.CloseSession(session); entered <- nil }()
	if err := cl.machine.Submit(sequencer.Request{Wire: q, Launch: w.nodes[roleC].launch, Session: session, Command: p.Command, Cred: p.Cred, Allocation: p.Allocation}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // the session is noted as ended without the stream lock
	cl.serial.mu.Unlock()
	<-entered
	g.a.StopSnapshots()
	if err := g.gate.Close(t.Context(), g.id); err != nil {
		t.Fatal(err)
	}
	if cut, _ := cl.published.Newest(); cut.Slot.Serial != 1 || !cl.machine.Quiescent() {
		t.Fatalf("slot %d, quiescent %v", cut.Slot.Serial, cl.machine.Quiescent())
	}
}
