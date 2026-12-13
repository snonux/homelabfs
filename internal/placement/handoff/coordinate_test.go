package handoff

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/netip"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	rfence "git.buetow.org/homelabfs/internal/recovery/fence"
)

type coordFixture struct {
	mem    *coord.Memory
	ctl    *coord.MemoryClient
	policy int64
}

func newCoordFixture(t *testing.T) coordFixture {
	t.Helper()
	ctx := context.Background()
	mem, err := coord.NewMemory(testCluster)
	if err != nil {
		t.Fatal(err)
	}
	op, err := mem.Connect(coord.Operator)
	if err != nil {
		t.Fatal(err)
	}
	ctl, err := mem.Connect(coord.Controller)
	if err != nil {
		t.Fatal(err)
	}
	cfg := cluster.Config{Cluster: testCluster, Revision: 1}
	for i, n := range []record.UUID{nodeA, nodeB, nodeC, nodeW} {
		cfg.Nodes = append(cfg.Nodes, cluster.Node{ID: n, Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)})}})
	}
	for _, v := range []record.UUID{volA, volB} {
		cfg.Volumes = append(cfg.Volumes, cluster.Volume{ID: v, History: cluster.History{Generation: fill[record.UUID](0x91), Configuration: fill[record.UUID](0x92), Epoch: 1, CoordinatorTerm: 1},
			Members: []cluster.Member{{Node: nodeA, Role: cluster.Primary}, {Node: nodeB, Role: cluster.Sync}, {Node: nodeC, Role: cluster.Async}}})
	}
	s, err := op.PutPolicy(ctx, 0, coord.Policy{Format: 1, Mode: coord.Normal, Registry: cfg})
	if err != nil {
		t.Fatal(err)
	}
	return coordFixture{mem: mem, ctl: ctl, policy: s.Revision}
}

func (f coordFixture) reserveRequest() coord.ReserveRequest {
	return ReserveRequest(testAttempt, ctl1, []coord.MemberRevision{{Volume: volA}, {Volume: volB}}, fill[record.Hash](0x61), nil, f.policy)
}

func TestReserveClosureIsIdempotentUnderTheAttemptID(t *testing.T) {
	ctx := context.Background()
	f := newCoordFixture(t)
	req := f.reserveRequest()
	if req.Trigger != coord.TriggerSequencer {
		t.Fatalf("trigger %d", req.Trigger)
	}
	f.ctl.LoseNextCommitReply()
	first, err := ReserveClosure(ctx, f.ctl, req)
	if err != nil {
		t.Fatalf("reserve after a lost reply: %v", err)
	}
	again, err := ReserveClosure(ctx, f.ctl, req)
	if err != nil || again.Revision != first.Revision {
		t.Fatalf("resend: %v %d != %d", err, again.Revision, first.Revision)
	}
	h1, err := ReservationHash(first.Attempt)
	if err != nil {
		t.Fatal(err)
	}
	if h2, _ := ReservationHash(again.Attempt); h1 != h2 || first.Attempt.Reserved[0].History.Epoch != 2 {
		t.Fatalf("reservation changed or epoch not raised: %+v", again.Attempt.Reserved)
	}
	// A different request under the same attempt ID is not a resend.
	other := req
	other.Controller = coord.Launch{Node: nodeB, Incarnation: fill[record.UUID](0x99)}
	if _, err := ReserveClosure(ctx, f.ctl, other); !errors.Is(err, ErrReservation) {
		t.Fatalf("mismatched resend: %v", err)
	}
}

func TestActivateClosureReadsBeforeWriting(t *testing.T) {
	ctx := context.Background()
	f := newCoordFixture(t)
	if _, err := ReserveClosure(ctx, f.ctl, f.reserveRequest()); err != nil {
		t.Fatal(err)
	}
	hex := func(b byte) string { h := sha256.Sum256([]byte{b}); return HexHash(h) }
	req := coord.ActivateRequest{Attempt: testAttempt, Authority: hex(1), Manifest: hex(2),
		Sequencer: coord.Launch{Node: nodeC, Incarnation: fill[record.UUID](0x83)}, Partner: coord.Launch{Node: nodeB, Incarnation: fill[record.UUID](0x82)}}
	f.ctl.LoseNextCommitReply()
	acts, err := ActivateClosure(ctx, f.ctl, []record.UUID{volA, volB}, req)
	if err != nil || len(acts) != 2 {
		t.Fatalf("activate after a lost reply: %v %d", err, len(acts))
	}
	again, err := ActivateClosure(ctx, f.ctl, []record.UUID{volA, volB}, req)
	if err != nil || again[0].Revision != acts[0].Revision {
		t.Fatalf("resend wrote again: %v", err)
	}
	g, err := f.ctl.GetGrant(ctx, volA)
	if err != nil || g.Grant.Owner != nodeC {
		t.Fatalf("successor grant: %v %+v", err, g.Grant)
	}
}

// closeFixture is a two-domain RC08 close set of one predecessor.
type closeFixture struct {
	t   *testing.T
	p   record.TransitionPromise
	raw []byte
	inv []rfence.Domain
}

func newCloseFixture(t *testing.T) closeFixture {
	pred := fill[record.Hash](0x61)
	p := record.TransitionPromise{Transition: testAttempt, PredecessorAuthority: pred, RegistryRevision: 1, Epoch: 2, Term: 2,
		Exclusions: []record.NormalRef{{Stream: record.OriginStream{Cluster: testCluster, Volume: volA, Generation: fill[record.UUID](1), Configuration: fill[record.UUID](2), Epoch: 1, Origin: nodeA, Journal: fill[record.UUID](3)},
			Sequence: 1, Creator: launchOf(nodeA, 0x81), Kind: record.NormalCloseKind, SHA256: fill[record.Hash](4)}}}
	raw, err := record.EncodeTransitionPromise(p)
	if err != nil {
		t.Fatal(err)
	}
	return closeFixture{t: t, p: p, raw: raw, inv: []rfence.Domain{
		{Key: rfence.Key{Kind: rfence.SequencerGate, Launch: launchOf(nodeA, 0x81), Predecessor: pred}},
		{Key: rfence.Key{Kind: rfence.OriginChoice, Launch: launchOf(nodeW, 0x84), Predecessor: pred}},
	}}
}

func (f closeFixture) closer(v rfence.Verifier) *rfence.Closer {
	c, err := rfence.NewCloser(rfence.CloserConfig{Promises: []record.TransitionPromise{f.p}, Inventory: f.inv, Log: &memCompletions{}, Verifier: v})
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f closeFixture) reply(c *rfence.Closer, d rfence.Domain) {
	if err := c.Reply(context.Background(), rfence.Reply{Domain: d.Key, Answer: rfence.AnswerClosed, Promise: f.raw, Frontier: 3}); err != nil {
		f.t.Fatal(err)
	}
}

func TestCooperativeCloseNeedsTheWholeSet(t *testing.T) {
	f := newCloseFixture(t)
	c := f.closer(NoFence{})
	if _, err := CooperativeClose(c); !errors.Is(err, ErrNotClosed) {
		t.Fatalf("open set: %v", err)
	}
	for _, d := range f.inv {
		f.reply(c, d)
	}
	if ev, err := CooperativeClose(c); err != nil || len(ev) == 0 {
		t.Fatalf("closed set: %v", err)
	}
}

func TestCooperativeCloseRefusesAFence(t *testing.T) {
	ctx := context.Background()
	f := newCloseFixture(t)
	// A handoff stops no VM: the refusing verifier never lets an
	// attestation close a domain.
	att := rfence.Attestation{Ref: fill[record.Hash](9), Launch: launchOf(nodeA, 0x81)}
	if _, err := f.closer(NoFence{}).Fence(ctx, att); err == nil {
		t.Fatal("attestation accepted by the handoff verifier")
	}
	// A set some other verifier fenced is not close evidence either.
	c := f.closer(acceptAll{})
	if _, err := c.Fence(ctx, att); err != nil {
		t.Fatal(err)
	}
	f.reply(c, f.inv[1])
	if _, err := CooperativeClose(c); !errors.Is(err, ErrFenced) {
		t.Fatalf("fenced set: %v", err)
	}
}

type acceptAll struct{}

func (acceptAll) Verify(rfence.Attestation) error { return nil }

type memCompletions struct{ recs []rfence.Completion }

func (m *memCompletions) AppendCompletion(_ context.Context, c rfence.Completion) error {
	m.recs = append(m.recs, c)
	return nil
}
