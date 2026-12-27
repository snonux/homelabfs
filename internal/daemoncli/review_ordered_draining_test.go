package daemoncli

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/transport"
)

// Only C's synchronous restart dials go through here. Observe their
// absolute deadlines directly, independent of scheduler speed.
type reviewRestartNetwork struct {
	transport.TCP
	to     []netip.AddrPort
	until  []time.Time
	before func(int) error
}

func (n *reviewRestartNetwork) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	until, _ := ctx.Deadline()
	n.until = append(n.until, until)
	n.to = append(n.to, remote)
	if err := n.before(len(n.to)); err != nil {
		return nil, err
	}
	return n.TCP.Dial(ctx, local, remote)
}

type reviewRestartPair struct {
	*restartExchange
	network  *reviewRestartNetwork
	server   *replicationServe
	auth     record.NormalAuthority
	digest   record.Hash
	previous record.Launch
}

// Start the real listeners without their application loops, so this test
// alone can receive STATUS. No ordinary session is held open.
func reviewOrderedPeer(t *testing.T) reviewRestartPair {
	t.Helper()
	s := newServeCluster(t)
	o := defaultServeOptions
	o.restartPort, o.timeout, o.tick = freePort(t), 15*time.Second, time.Millisecond
	for i := range s.configs {
		startSolo(t, s, i, o, restartKeys)
	}
	a := s.install(0, 1)
	server := s.serves[0]
	if ok, err := server.node.InstallAuthority(); !ok || err != nil {
		t.Fatal("A installation", err)
	}
	closeSolo(t, s.serves[2])
	c := startSolo(t, s, 2, o, restartKeys)
	old, known, err := c.node.PreviousLaunch(t.Context())
	if !known || err != nil {
		t.Fatal("previous launch", err)
	}
	_, hash, ok := (normalnode.RestartSessions{Node: c.node}).Candidate()
	if !ok {
		t.Fatal("C has no candidate")
	}
	n := &reviewRestartNetwork{}
	addr, err := c.recoveryEndpoint.Address()
	if err != nil {
		t.Fatal(err)
	}
	dialer, err := transport.New(transport.Config{Identity: c.node.Identity(), Registry: c.registry, Local: addr, Network: n,
		Authorizer: normalnode.RestartSessions{Node: c.node}, Normal: true, Timeout: time.Minute, MaxConnections: 4,
		Limits: transport.Limits{Message: 1 << 20, Queue: 4, Bytes: 2 << 20, Operations: 4}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dialer.Close() })
	svc := &replicationServe{registry: c.registry, port: c.port, opts: c.opts, recoveryEndpoint: dialer, faults: c.faults}
	x := &restartExchange{service: svc, replicaExclusion: replicaExclusion{node: c.node}}
	t.Cleanup(x.close)
	return reviewRestartPair{x, n, server, a, hash, old}
}

func TestReviewOrderedDrainingDialBudget(t *testing.T) {
	p := reviewOrderedPeer(t)
	n := p.network
	n.before = func(int) error { return io.EOF }
	a, _ := p.service.restartAddress(p.auth.Sequencer.Node)
	b, _ := p.service.restartAddress(p.auth.OwnerPartner.Node)
	got, err := p.Revoke(t.Context(), []record.UUID{p.auth.Sequencer.Node})
	if err != nil || len(got) != 0 || p.found.Reachable || !slices.Equal(n.to, []netip.AddrPort{b, a, a}) {
		t.Fatalf("want one B dial, two A dials and no confirmation, got %v, %v, %v", n.to, got, err)
	}
	if n.until[1].IsZero() || !n.until[1].Equal(n.until[2]) {
		t.Fatalf("sequencer dials did not share one deadline, %v", n.until)
	}
}

func TestReviewOrderedDrainingStop(t *testing.T) {
	p := reviewOrderedPeer(t)
	n := p.network
	for _, want := range []error{io.ErrUnexpectedEOF, net.ErrClosed, context.Canceled} {
		ctx, cancel := context.WithCancel(t.Context())
		n.to = nil
		n.before = func(int) error {
			if errors.Is(want, context.Canceled) {
				cancel()
				return io.EOF
			}
			return want
		}
		err := p.confirm(ctx, p.auth.Sequencer, p.previous.Incarnation, p.digest)
		cancel()
		if !errors.Is(err, want) || len(n.to) != 1 || p.control != nil {
			t.Fatalf("after %v got %v, dials %v", want, err, n.to)
		}
	}
}

func TestReviewOrderedDrainingContinuity(t *testing.T) {
	p := reviewOrderedPeer(t)
	p.network.before = func(int) error { return io.EOF }
	a, old, h := p.auth.Sequencer, p.previous.Incarnation, p.digest
	check := func(target record.Launch, prior record.UUID, hash record.Hash) {
		t.Helper()
		p.network.to = nil
		if err := p.confirm(t.Context(), target, prior, hash); !errors.Is(err, normalnode.ErrNotReady) || len(p.network.to) != 1 {
			t.Fatalf("wanted stale evidence refused before redial, %v, %v", err, p.network.to)
		}
	}
	check(a, p.node.Identity().Incarnation, h)
	check(record.Launch{Node: a.Node, Incarnation: old}, old, h)
	other := h
	other[0] ^= 1
	check(a, old, other)
	p.network.before = func(int) error {
		if err := p.node.Replication().Install(p.auth); err != nil {
			t.Fatal(err)
		}
		return io.EOF
	}
	check(a, old, h)
}

// First A has no pin. Before the next real handshake it gets the
// correct old pin, but on a second installation of the same authority.
// Neither connection can confirm exclusion.
func TestReviewOrderedDrainingChangedA(t *testing.T) {
	p := reviewOrderedPeer(t)
	a := p.server.node.Replication()
	if _, ok := a.Authorizer().Expected(p.previous.Node); ok {
		t.Fatal("wanted a sequencer with no pin")
	}
	p.network.before = func(i int) error {
		if i == 2 {
			if err := a.Install(p.auth); err != nil {
				t.Fatal(err)
			}
			if err := a.ExpectIncarnation(p.previous); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	}
	conn, err := p.connectSequencer(t.Context(), p.auth.Sequencer, p.previous.Incarnation, p.digest)
	if conn != nil {
		_ = conn.Close()
		t.Fatal("accepted a missing pin or a discontinuous A")
	}
	if !errors.Is(err, io.EOF) || len(p.network.to) != 2 {
		t.Fatalf("wanted two refused handshakes, got %v, %v", err, p.network.to)
	}
}

// The acceptor sees STATUS, then the reply is lost. No further dial is
// allowed, even though the same EOF was retryable during the handshake.
func TestReviewOrderedDrainingLostStatus(t *testing.T) {
	p := reviewOrderedPeer(t)
	if err := p.server.node.Replication().ExpectIncarnation(p.previous); err != nil {
		t.Fatal(err)
	}
	p.network.before = func(i int) error {
		if i > 1 {
			return net.ErrClosed
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.confirm(ctx, p.auth.Sequencer, p.previous.Incarnation, p.digest) }()
	conn, err := p.server.recoveryEndpoint.Accept(ctx)
	if err != nil {
		cancel()
		t.Fatal("no connection", err, <-done)
	}
	f, err := conn.Receive(ctx)
	_ = conn.Close()
	failure := <-done
	if err != nil || f.Kind != transport.Status || f.Binding != p.previous.Incarnation || !slices.Equal(f.Body, p.digest[:]) {
		t.Fatalf("expected the bound STATUS, got kind %v, %v", f.Kind, err)
	}
	if failure == nil || p.control != nil || len(p.network.to) != 1 {
		t.Fatalf("after lost STATUS reply, error %v and dials %v", failure, p.network.to)
	}
}
