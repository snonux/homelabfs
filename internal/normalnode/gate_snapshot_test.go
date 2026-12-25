package normalnode

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

// giveRights gives a node that has no authority yet the rights that a takeover can stop.
func giveRights(r *Replication) {
	r.roles.cfg.rights = func(a record.NormalAuthority, hash record.Hash) (out []*fence.Participant, err error) {
		for _, key := range participant.Rights(a, hash, r.local) {
			p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: key}, Predecessor: a, Store: openFloor{}, Flush: new(sequencer.Issued)})
			if err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return out, nil
	}
}

// The barrier on an A whose right is stopped: it does not close, shows no cut and places no record,
// and it does not wait for its limit. What A has accepted stays unfinished.
func TestNoSnapshotOfAStoppedA(t *testing.T) {
	g := newGateWorld(t, func(w *simWorld) { giveRights(w.nodes[roleA].r) })
	g.a.AdmitSnapshots(g.in.Generation)
	g.wantRefused("done", false)
	g.settle()
	if err := g.gate.Close(t.Context(), g.id); err != nil {
		t.Fatal(err)
	}
	if cut, err := g.a.SnapshotCut(t.Context(), g.in.Generation, g.id); err != nil || cut.Cut.Slot.Serial != 1 {
		t.Fatal(cut.Cut, err)
	}
	link := g.a.SnapshotLink(g.in)
	cl, err := g.a.roles.closureFor(g.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	next := cl.serial.Next()
	rightOf(t, g.a, fence.SequencerGate).Stop()
	began := time.Now()
	if err := g.gate.Close(t.Context(), g.id); !errors.Is(err, ErrGateStopped) || time.Since(began) > 5*time.Second {
		t.Fatal("the gate:", err)
	}
	if _, err := g.a.SnapshotCut(t.Context(), g.in.Generation, g.id); !errors.Is(err, ErrGateStopped) {
		t.Fatal("the cut:", err)
	}
	if frame, err := link.Place(t.Context(), id(5), record.NormalGrant{}); !errors.Is(err, ErrGateStopped) || frame != nil {
		t.Fatal("a record:", err)
	}
	if err := g.a.SnapshotCurrent(g.in.Generation); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatal("the barrier goes on:", err)
	}
	if cl.serial.Next() != next {
		t.Fatal("A wrote a frame")
	}
}

// A's asks hang on its right, to the end of the send; B's answers on the right of its memory, to
// the end of the write.
func TestSnapshotAsksHangOnTheRights(t *testing.T) {
	p := newPartnerWorld(t, func(w *simWorld) { giveRights(w.nodes[roleA].r); giveRights(w.nodes[roleB].r) })
	a, b := p.nodes[roleA].r, p.nodes[roleB].r
	b.AnswerSnapshots(p.answer)
	p.wantDecision(record.SnapshotOK)

	// The stop of B comes while its store works: Drain waits for the store, and the answer holds.
	mine := rightOf(t, b, fence.PartnerMemory)
	begun, end := make(chan struct{}), make(chan struct{})
	b.AnswerSnapshots(func(ctx context.Context, ask record.SnapshotAsk, authority func() (record.NormalAuthority, error)) (record.SnapshotAnswer, error) {
		close(begun)
		<-end
		return p.answer(ctx, ask, authority)
	})
	said := make(chan record.SnapshotAnswer, 1)
	go func() {
		a, _ := p.link.Ask(t.Context(), record.SnapshotAsk{Op: record.SnapshotDecide, Body: []byte("end")})
		said <- a
	}()
	<-begun
	mine.Stop()
	soon, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := mine.Drain(soon); err == nil {
		t.Fatal("Drain does not wait for the store of B")
	}
	close(end)
	if got := <-said; got.State != record.SnapshotOK {
		t.Fatalf("the ask that had begun: %+v", got)
	}
	if err := mine.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	b.AnswerSnapshots(p.answer)
	asked := p.asked.Load()
	p.wantDecision(record.SnapshotBusy)
	if a, err := p.ask(record.SnapshotFetch); err != nil || a.State != record.SnapshotBusy || p.asked.Load() != asked {
		t.Fatalf("a stopped B: %+v, %v, and its store was asked", a, err)
	}
	if err := p.net.carriers[roleB].LastError(); err == nil || !strings.Contains(err.Error(), "snapshot ask") {
		t.Fatal("B says", err)
	}
	p.wantReady(roleB, true)

	// The stop of A comes while an ask is on its way out.
	his := rightOf(t, a, fence.SequencerGate)
	out, on := make(chan struct{}), make(chan struct{})
	p.net.refuse.set(func(f transport.Frame) error {
		if c, err := record.DecodeControl(f.Body); err == nil {
			if _, ok := c.Payload.(record.SnapshotAsk); ok {
				close(out)
				<-on
			}
		}
		return nil
	})
	go func() {
		_, _ = p.link.Ask(t.Context(), record.SnapshotAsk{Op: record.SnapshotFetch})
		said <- record.SnapshotAnswer{}
	}()
	<-out
	his.Stop()
	soon, cancel = context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := his.Drain(soon); err == nil {
		t.Fatal("Drain does not wait for the ask of A")
	}
	close(on)
	<-said
	if err := his.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ask(record.SnapshotFetch); !errors.Is(err, ErrSnapshotAuthority) && !errors.Is(err, ErrGateStopped) {
		t.Fatal("a stopped A asks:", err) // a second one would close out twice
	}
}

// The stream of A: a step that waited for the lock when the stop came is refused, a right is held
// over what follows the lock, quiet installs nothing, and A's own origin goes on.
func TestTheStreamTakesTheRight(t *testing.T) {
	w := newClientWorldLimited(t, 9600, ClientOptions{ReadTimeout: time.Second}, simLimits, withRights)
	cl, right := w.closureOfA(), rightOf(t, w.nodes[roleA].r, fence.SequencerGate)
	leave, err := cl.serial.hold(t.Context(), func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	cl.serial.mu.Lock()
	waits := make(chan error, 2)
	for range 2 {
		go func() {
			waits <- cl.serial.Sequence(context.Background(), func(context.Context) error { t.Error("it ran"); return nil })
		}()
	}
	time.Sleep(5 * time.Millisecond)
	right.Stop()
	cl.serial.mu.Unlock()
	for range 2 {
		if err := <-waits; !errors.Is(err, ErrGateStopped) || !errors.Is(err, fence.ErrGated) {
			t.Fatal(err)
		}
	}
	soon, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if right.Drain(soon) == nil {
		t.Fatal("the right is not held")
	}
	leave()
	if err := right.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	own := func(position uint64) ([]byte, error) {
		return record.EncodeNormal(record.NormalRecord{Stream: cl.serial.Stream(), Sequence: position, Operation: id(7), Creator: w.nodes[roleA].launch, Payload: record.NormalFrontier{Stream: cl.serial.Stream()}})
	}
	frame, err := own(cl.serial.Next())
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(frame)
	if err != nil {
		t.Fatal(err)
	}
	if err := cl.serial.quiet(func() error { return cl.serial.Ledger().Install(t.Context(), ref, frame) }); err == nil {
		t.Fatal("a frame without the right")
	}
	if _, err := (ownerStream{cl.serial}).Place(t.Context(), own); err != nil || cl.serial.Next() != 2 {
		t.Fatal("A's own origin, which has another right:", err)
	}
	if _, err := cl.serial.Place(t.Context(), own); !errors.Is(err, ErrGateStopped) || errors.Is(err, segment.ErrNoRoom) || cl.serial.Next() != 2 {
		t.Fatal(err)
	}
}

// Without the right of A in its rights no closure is built.
func TestNoClosureWithoutItsGate(t *testing.T) {
	w, _ := newRoleWorld(t, 9610)
	r := w.nodes[roleA].r
	r.roles.cfg.rights = func(record.NormalAuthority, record.Hash) ([]*fence.Participant, error) { return nil, nil }
	if err := r.Install(w.authority); !errors.Is(err, ErrNotReady) || r.Installed() || r.roles.closure != nil {
		t.Fatal(err)
	}
}

// catchGrant keeps the grant that A sends.
type catchGrant struct {
	Carrier
	frame *[]byte
}

func (c catchGrant) Grant(_ context.Context, _ record.Launch, frame []byte) error {
	*c.frame = bytes.Clone(frame)
	return nil
}

// A's own origin has a grant when the gate stops. What it chooses hangs on its own right and not
// on the gate's: its frames go into the stream that both share, until OriginChoice stops too.
func TestTheOwnOriginOfAStoppedGate(t *testing.T) {
	for _, chooses := range []bool{true, false} {
		var grant []byte
		w, b := newRoleWorldWith(t, 9620, func(i int, c *RoleConfig) {
			if i == roleA {
				c.Carrier = catchGrant{c.Carrier, &grant}
			}
		})
		a := w.nodes[roleA].r
		giveRights(a)
		w.install()
		b.connectAll()
		cl, err := a.roles.closureFor(a.hash)
		if err != nil {
			t.Fatal(err)
		}
		q, p := b.claim(roleA, "own")
		q.Document.Internal.Intent = createIntent(p)
		if err := cl.sequence(t.Context(), func(ctx context.Context) error {
			if err := cl.machine.Submit(sequencer.Request{Wire: q, Launch: w.nodes[roleA].launch, Command: p.Command, Cred: p.Cred, Allocation: p.Allocation}); err != nil {
				return err
			}
			b.claims[q.Operation] = q
			_, err := cl.pump(ctx, q.Operation)
			return err
		}); err != nil || grant == nil {
			t.Fatal(err)
		}
		next := cl.serial.Next()
		rightOf(t, a, fence.SequencerGate).Stop()
		if !chooses {
			rightOf(t, a, fence.OriginChoice).Stop()
		}
		if err = b.bind(roleA, grant); err == nil {
			o, _ := a.Origin()
			err = o.HandleGrant(t.Context(), grant)
		}
		if wrote := cl.serial.Next() > next; wrote != chooses || chooses != (err == nil) || errors.Is(err, ErrGateStopped) {
			t.Fatalf("its own right holds: %v, it wrote: %v, %v", chooses, wrote, err)
		}
	}
}
