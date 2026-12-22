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
	// ran counts the permits B's store recorded.
	ran atomic.Int64
}

// newPartnerWorld connects A-B and A-C. B's store answers OK, and a permit
// only when while lets it.
func newPartnerWorld(t *testing.T) *partnerWorld {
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

func (p *partnerWorld) answer(_ context.Context, ask record.SnapshotAsk, while func(func() error) error) (record.SnapshotAnswer, error) {
	p.asked.Add(1)
	a := record.SnapshotAnswer{Nonce: ask.Nonce, State: record.SnapshotOK}
	if ask.Op != record.SnapshotPermit {
		a.State = record.SnapshotEnd
		return a, nil
	}
	err := while(func() error { p.ran.Add(1); return nil })
	if err != nil {
		a.State = record.SnapshotBusy
	}
	return a, err
}

func (p *partnerWorld) ask(op uint8) (record.SnapshotAnswer, error) {
	ctx, cancel := context.WithTimeout(p.t.Context(), 200*time.Millisecond)
	defer cancel()
	a := record.SnapshotAsk{Op: op}
	if op == record.SnapshotPermit {
		a.Body = []byte("released")
	}
	return p.link.Ask(ctx, a)
}

func (p *partnerWorld) wantPermit(want uint8) {
	p.t.Helper()
	n := p.ran.Load()
	a, err := p.ask(record.SnapshotPermit)
	if err != nil || a.State != want || (p.ran.Load() > n) != (want == record.SnapshotOK) {
		p.t.Fatalf("permit: %+v %v, recorded %d after %d; want state %d", a, err, p.ran.Load(), n, want)
	}
}

// B answers BUSY without a store, then from its store; the session lives on.
func TestSnapshotAskReachesB(t *testing.T) {
	p := newPartnerWorld(t)
	p.wantPermit(record.SnapshotBusy)
	b := p.nodes[roleB].r
	b.AnswerSnapshots(p.answer)
	p.wantPermit(record.SnapshotOK)
	if err := b.whileOpen(record.Hash{1}, func() error { t.Error("ran under another authority"); return nil }); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatalf("another authority: %v", err)
	}
	if a, err := p.ask(record.SnapshotFetch); err != nil || a.State != record.SnapshotEnd {
		t.Fatalf("fetch: %+v %v", a, err)
	}
	b.AnswerSnapshots(nil)
	p.wantPermit(record.SnapshotBusy)
	p.wantReady(roleA, true)
	if n := len(p.nodes[roleA].r.snapshot.partner.waiting); n != 0 {
		t.Fatalf("%d asks still wait", n)
	}
}

// The promise that closes the authority at B, of which A hears nothing,
// ends the permits: A still holds itself for the sequencer and B records
// none. The answer is BUSY or none, by whether B's roles are gone as well.
func TestSnapshotPermitEndsWithThePromise(t *testing.T) {
	p := newPartnerWorld(t)
	b := p.nodes[roleB].r
	b.AnswerSnapshots(p.answer)
	hash, err := record.NormalAuthorityHash(p.authority)
	if err != nil {
		t.Fatal(err)
	}
	v := p.authority.Volumes[0]
	exclusion := record.NormalRef{Stream: record.OriginStream{Cluster: p.authority.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch,
		Origin: p.authority.Sequencer.Node, Journal: sim.UUID(1, "journal")}, Sequence: 1, Creator: p.authority.Sequencer, Kind: record.NormalCloseKind, SHA256: record.Hash{1}}
	r, err := p.promises.Promise(t.Context(), p.authority, record.TransitionPromise{Transition: sim.UUID(1, "transition"), PredecessorAuthority: hash, RegistryRevision: p.authority.RegistryRevision,
		Epoch: v.Epoch + 1, Term: 2, Exclusions: []record.NormalRef{exclusion}}, &noGrant{})
	if err != nil || r.Outcome != promise.Accepted {
		t.Fatalf("promise: %v %v", r.Outcome, err)
	}
	if err := p.nodes[roleA].r.SnapshotCurrent(p.link.in.Generation); err != nil {
		t.Fatalf("A knows of the promise: %v", err)
	}
	p.wantPermit(record.SnapshotBusy)
	b.Authorizer().Uninstall()
	if a, err := p.ask(record.SnapshotPermit); err == nil || p.ran.Load() != 0 {
		t.Fatalf("B without roles: %+v %v", a, err)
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
