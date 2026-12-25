package normalnode

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// partnerWorld is the carrier world with the snapshot gate on every node and
// a promise floor at B.
type partnerWorld struct {
	*simWorld
	net      *memNet
	promises *promise.Store
	link     SnapshotLink
	asked    atomic.Int64
	// ran counts the decisions B's store recorded.
	ran atomic.Int64
}

// newPartnerWorld connects A-B and A-C. B's store answers OK, and a decision
// only under an open authority.
func newPartnerWorld(t *testing.T, before ...func(*simWorld)) *partnerWorld {
	t.Helper()
	w, n := newCarrierWorld(t, 31, true)
	p := &partnerWorld{simWorld: w, net: n}
	root, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	v := w.authority.Volumes[0]
	if p.promises, err = promise.Open(t.Context(), root, promise.Config{Cluster: w.authority.Cluster, Generation: w.authority.RecoveryGeneration}); err != nil {
		t.Fatal(err)
	}
	if st, err := p.promises.Startup(t.Context(), promise.Lineage{Cluster: w.authority.Cluster, Generation: w.authority.RecoveryGeneration, Volume: v.Volume}, nil, &noGrant{}); err != nil {
		t.Fatalf("startup %v: %v", st, err)
	}
	for i, node := range w.nodes {
		store := p.promises
		if i != roleB {
			store = nil
		}
		node.r.attachSnapshotGate(n.carriers[i], store)
	}
	for _, edit := range before {
		edit(w)
	}
	w.install()
	n.open(roleA, roleB)
	n.open(roleA, roleC)
	in, ok := w.nodes[roleA].r.SnapshotInstalled()
	if !ok {
		t.Fatal("no install")
	}
	p.link = w.nodes[roleA].r.SnapshotLink(in)
	return p
}

func (p *partnerWorld) answer(_ context.Context, ask record.SnapshotAsk, authority func() (record.NormalAuthority, error)) (record.SnapshotAnswer, error) {
	p.asked.Add(1)
	a := record.SnapshotAnswer{Nonce: ask.Nonce, State: record.SnapshotOK}
	if ask.Op != record.SnapshotDecide {
		a.State = record.SnapshotEnd
		return a, nil
	}
	_, err := authority()
	if err != nil {
		a.State = record.SnapshotBusy
	} else {
		p.ran.Add(1)
	}
	return a, err
}

// ask waits for an answer that comes, on a loaded machine after more than a moment.
func (p *partnerWorld) ask(op uint8) (record.SnapshotAnswer, error) {
	return p.askWithin(gcWait, op)
}

// askWithin is for an answer that may never come.
func (p *partnerWorld) askWithin(limit time.Duration, op uint8) (record.SnapshotAnswer, error) {
	ctx, cancel := context.WithTimeout(p.t.Context(), limit)
	defer cancel()
	a := record.SnapshotAsk{Op: op}
	if op == record.SnapshotDecide {
		a.Body = []byte("end")
	}
	return p.link.Ask(ctx, a)
}

func (p *partnerWorld) wantDecision(want uint8) {
	p.t.Helper()
	n := p.ran.Load()
	a, err := p.ask(record.SnapshotDecide)
	if err != nil || a.State != want || (p.ran.Load() > n) != (want == record.SnapshotOK) {
		p.t.Fatalf("decision: %+v %v, recorded %d after %d; want state %d", a, err, p.ran.Load(), n, want)
	}
}

// B answers BUSY without a store, then from its store; the session lives on.
func TestSnapshotAskReachesB(t *testing.T) {
	p := newPartnerWorld(t)
	p.wantDecision(record.SnapshotBusy)
	b := p.nodes[roleB].r
	b.AnswerSnapshots(p.answer)
	p.wantDecision(record.SnapshotOK)
	if _, err := b.openAuthority(record.Hash{1}); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatalf("another authority: %v", err)
	}
	if a, err := p.ask(record.SnapshotFetch); err != nil || a.State != record.SnapshotEnd {
		t.Fatalf("fetch: %+v %v", a, err)
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	asked := p.asked.Load()
	for range 20 { // a caller that is gone already sends nothing
		if _, err := p.link.Ask(gone, record.SnapshotAsk{Op: record.SnapshotFetch}); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	p.wantDecision(record.SnapshotOK) // B served all that was sent before it
	if n := p.asked.Load() - asked; n != 1 {
		t.Fatalf("B got %d asks", n)
	}
	b.AnswerSnapshots(nil)
	p.wantDecision(record.SnapshotBusy)
	p.wantReady(roleA, true)
	if n := len(p.nodes[roleA].r.snapshot.partner.waiting); n != 0 {
		t.Fatalf("%d asks still wait", n)
	}
}

// The promise that closes the authority at B, of which A hears nothing,
// ends the decisions: A still holds itself for the sequencer and B records
// none. The answer is BUSY or none, by whether B's roles are gone as well.
func TestSnapshotDecisionEndsWithThePromise(t *testing.T) {
	p := newPartnerWorld(t)
	b := p.nodes[roleB].r
	b.AnswerSnapshots(p.answer)
	p.promise(t.Context())
	if err := p.nodes[roleA].r.SnapshotCurrent(p.link.in.Generation); err != nil {
		t.Fatalf("A knows of the promise: %v", err)
	}
	p.wantDecision(record.SnapshotBusy)
	b.Authorizer().Uninstall()
	if a, err := p.askWithin(200*time.Millisecond, record.SnapshotDecide); err == nil || p.ran.Load() != 0 {
		t.Fatalf("B without roles: %+v %v", a, err)
	}
	hash, err := record.NormalAuthorityHash(p.authority)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.openAuthority(hash); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatalf("B without roles: %v", err)
	}
}

// promise has B promise the authority to a successor.
func (p *partnerWorld) promise(ctx context.Context) {
	t := p.t
	t.Helper()
	hash, err := record.NormalAuthorityHash(p.authority)
	if err != nil {
		t.Fatal(err)
	}
	v := p.authority.Volumes[0]
	exclusion := record.NormalRef{Stream: record.OriginStream{Cluster: p.authority.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch,
		Origin: p.authority.Sequencer.Node, Journal: sim.UUID(1, "journal")}, Sequence: 1, Creator: p.authority.Sequencer, Kind: record.NormalCloseKind, SHA256: record.Hash{1}}
	r, err := p.promises.Promise(ctx, p.authority, record.TransitionPromise{Transition: sim.UUID(1, "transition"), PredecessorAuthority: hash, RegistryRevision: p.authority.RegistryRevision,
		Epoch: v.Epoch + 1, Term: 2, Exclusions: []record.NormalRef{exclusion}}, &noGrant{})
	if err != nil || r.Outcome != promise.Accepted {
		t.Fatalf("promise: %v %v", r.Outcome, err)
	}
}

// A decision that B's disk holds up delays no promise, and the promise fails
// nothing: B records under the check it made before (B2 of the bb5 review).
func TestSlowDecisionDelaysNoPromise(t *testing.T) {
	p := newPartnerWorld(t)
	b := p.nodes[roleB].r
	entered, leave, left := make(chan struct{}), make(chan struct{}), make(chan struct{})
	b.AnswerSnapshots(func(ctx context.Context, ask record.SnapshotAsk, authority func() (record.NormalAuthority, error)) (record.SnapshotAnswer, error) {
		defer close(left)
		_, err := authority()
		close(entered)
		<-leave // the disk
		return record.SnapshotAnswer{Nonce: ask.Nonce, State: record.SnapshotOK}, err
	})
	go func() { _, _ = p.ask(record.SnapshotDecide) }()
	<-entered
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	p.promise(ctx) // hangs, then fails, when the decision holds the store
	if err := p.promises.Closed(p.authority); !errors.Is(err, promise.ErrClosed) {
		t.Fatalf("after the promise: %v", err)
	}
	// The session works on meanwhile: a further ask is answered, with BUSY.
	if a, err := p.ask(record.SnapshotFetch); err == nil && a.State != record.SnapshotBusy {
		t.Fatalf("a second ask: %+v", a)
	}
	close(leave)
	<-left
}

// A store that hangs holds up nothing else that B's carrier carries (N1 of the
// second bb5 review), and serves again once it returns.
func TestHungStoreLeavesTheCarrier(t *testing.T) {
	p := newPartnerWorld(t)
	b := p.nodes[roleB].r
	entered, leave := make(chan struct{}), make(chan struct{})
	b.AnswerSnapshots(func(ctx context.Context, ask record.SnapshotAsk, authority func() (record.NormalAuthority, error)) (record.SnapshotAnswer, error) {
		if ask.Op == record.SnapshotDecide {
			close(entered)
			<-leave // the disk
		}
		return p.answer(ctx, record.SnapshotAsk{Nonce: ask.Nonce, Op: record.SnapshotFetch}, authority)
	})
	hung := make(chan error, 1)
	go func() {
		_, err := p.link.Ask(p.t.Context(), record.SnapshotAsk{Op: record.SnapshotDecide, Body: []byte("end")})
		hung <- err
	}()
	<-entered
	p.net.settle() // hangs while the store holds the worker
	for range 3 {
		if a, err := p.ask(record.SnapshotFetch); err != nil || a.State != record.SnapshotBusy {
			t.Fatalf("while the store hangs: %+v %v", a, err)
		}
	}
	p.wantReady(roleA, true)
	close(leave)
	if err := <-hung; err != nil {
		t.Fatal(err)
	}
	for range 50 { // no reply of the store overtakes its own slot
		if a, err := p.ask(record.SnapshotFetch); err != nil || a.State != record.SnapshotEnd {
			t.Fatalf("after it: %+v %v", a, err)
		}
	}
}

// An ask of an earlier install, one from C or for C, an answer to nobody
// and one on a lifetime without the gate reach no store.
func TestSnapshotAskNeedsTheInstalledPair(t *testing.T) {
	p := newPartnerWorld(t)
	for _, n := range p.nodes {
		n.r.AnswerSnapshots(p.answer)
	}
	if err := p.net.send(roleB, roleA, record.SnapshotAnswer{Nonce: sim.UUID(1, "nobody"), State: record.SnapshotOK}); err != nil {
		t.Fatal(err)
	}
	p.net.settle()
	p.wantReady(roleA, true)
	ask := record.SnapshotAsk{Nonce: sim.UUID(1, "n"), Op: record.SnapshotFetch}
	for _, pair := range [][2]int{{roleC, roleA}, {roleA, roleC}, {roleB, roleA}} {
		if err := p.net.send(pair[0], pair[1], ask); err == nil {
			t.Fatalf("%v: sent", pair)
		}
	}
	ac := p.net.b.sessions[[2]int{roleA, roleC}]
	if err := p.net.carriers[roleA].Deliver(transport.Live, p.net.forge(ac, roleC, roleA, ask)); err != nil {
		t.Fatal(err)
	}
	p.net.settle()
	a := p.nodes[roleA].r.snapshot
	a.partner.serving <- struct{}{} // after any store call the worker started
	<-a.partner.serving
	if p.asked.Load() != 0 {
		t.Fatal("a forged ask reached a store")
	}
	if err := p.nodes[roleA].r.Install(p.authority); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ask(record.SnapshotFetch); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatalf("an ask of the earlier install: %v", err)
	}
	if _, err := p.link.Place(t.Context(), sim.UUID(1, "set"), record.SnapshotBarrier{}); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatalf("a record of the earlier install: %v", err)
	}
}

// The carrier's own check, behind the Authorizer: an ask or an answer whose
// header is not the session's reaches neither the store nor a waiting asker.
func TestSnapshotControlChecksItsSession(t *testing.T) {
	p := newPartnerWorld(t)
	b := p.nodes[roleB].r
	b.AnswerSnapshots(p.answer)
	nonce := sim.UUID(1, "waiting")
	wait := make(chan record.SnapshotAnswer, 1)
	b.snapshot.partner.waiting[nonce] = wait
	ours := record.ControlHeader{Authority: record.Hash{1}, Closure: p.authority.Closure, Sender: p.authority.OwnerPartner, Receiver: p.authority.Sequencer, Session: sim.UUID(1, "session")}
	theirs := reversed(ours)
	theirs.Session = sim.UUID(1, "another session")
	for _, payload := range []any{record.SnapshotAsk{Nonce: nonce, Op: record.SnapshotFetch}, record.SnapshotAnswer{Nonce: nonce, State: record.SnapshotOK}} {
		if err := b.snapshotControl(t.Context(), p.net.carriers[roleB], carrierLink{header: ours, launch: p.authority.Sequencer}, record.NormalControl{Header: theirs, Payload: payload}); err == nil {
			t.Errorf("%T of another session was accepted", payload)
		}
	}
	if p.asked.Load() != 0 || len(wait) != 0 {
		t.Fatalf("%d asks and %d answers of another session arrived", p.asked.Load(), len(wait))
	}
}

// Records take positions in A's stream between the ones of normal work,
// and A keeps publishing.
func TestSnapshotRecordInAsStream(t *testing.T) {
	g := newGateWorld(t)
	g.a.AdmitSnapshots(g.in.Generation)
	link := g.a.SnapshotLink(g.in)
	set := sim.UUID(1, "set")
	place := func() record.NormalRef {
		frame, err := link.Place(t.Context(), set, record.SnapshotBarrier{Closure: g.id, Set: set, Phase: record.SnapshotRequested, Request: record.Hash{1}, GateMS: 1, CutMS: 1, HoldMS: 1})
		if err != nil {
			t.Fatal(err)
		}
		ref, err := record.NormalReference(frame)
		if err != nil || ref.Kind != record.NormalSnapshotBarrierKind || ref.Creator != g.a.local {
			t.Fatalf("placed %+v: %v", ref, err)
		}
		return ref
	}
	first := place()
	g.wantRefused("between", false)
	g.settle()
	if second := place(); second.Stream != first.Stream || second.Sequence <= first.Sequence+1 {
		t.Fatalf("positions %d and %d around a published request", first.Sequence, second.Sequence)
	}
	g.wantRefused("after", false)
	g.settle()
	g.wantResolved()
}
