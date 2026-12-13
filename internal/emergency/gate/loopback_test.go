package gate

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/transport"
)

// endpoint starts a loopback transport endpoint for node n at 127.0.0.k
// with the shared static registry (every node holds a valid entry).
func endpoint(t *testing.T, n byte, k int, a transport.Authorizer) *transport.Endpoint {
	t.Helper()
	r, err := cluster.New(clusterConfig())
	if err != nil {
		t.Fatal(err)
	}
	e, err := transport.New(transport.Config{Registry: r, Identity: ident(n),
		Local: netip.MustParseAddrPort(fmt.Sprintf("127.0.0.%d:0", k)), Network: transport.TCP{},
		Limits: transport.Limits{Message: 4096, Queue: 32, Bytes: 65536, Operations: 32}, MaxConnections: 8,
		Timeout: time.Second, Authorizer: a})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := e.Listen(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e
}

func dial(ctx context.Context, from, to *transport.Endpoint, peer byte, class transport.Class) (*transport.Conn, *transport.Conn, error) {
	addr, err := to.Address()
	if err != nil {
		return nil, nil, err
	}
	c, err := from.Dial(ctx, fid(peer), addr, class)
	if err != nil {
		return nil, nil, err
	}
	d, err := to.Accept(ctx)
	if err != nil {
		return nil, nil, err
	}
	return c, d, nil
}

// TestLoopbackBarredPeerRefusedAndClosed runs the emergency Authorizer on
// designated node A's real endpoint. Barred node B holds a valid registry
// entry, valid transport keys and an established normal session; the
// emergency install closes that session and refuses B's reconnect, while
// grantee C may receive recovery data and report, but never acknowledge.
func TestLoopbackBarredPeerRefusedAndClosed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p := buildPolicies(t)
	gate := newAuthz(t, nodeA)
	a := endpoint(t, nodeA, 2, gate)
	b := endpoint(t, nodeB, 3, allowAll{})
	c := endpoint(t, nodeC, 4, allowAll{})
	if err := gate.Install(p.normal, a); err != nil {
		t.Fatal(err)
	}

	// Normal mode: B's old normal session works.
	bc, ad, err := dial(ctx, b, a, nodeA, transport.Control)
	if err != nil {
		t.Fatal(err)
	}
	if err := bc.Send(ctx, transport.OpenStream, fid(5), fid(6), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ad.Receive(ctx); err != nil {
		t.Fatalf("normal session refused: %v", err)
	}

	// Emergency with C (node 66 here) as the recovery-only grantee.
	granted := grantFor(t, nodeC)
	if err := gate.Install(granted.policy, a); err != nil {
		t.Fatal(err)
	}
	if err := closedNow(ad); err != nil {
		t.Fatalf("established barred session survived the policy change: %v", err)
	}
	if err := sendUntilClosed(ctx, bc); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dial(ctx, b, a, nodeA, transport.Control); err == nil {
		t.Fatal("barred peer with a valid registry entry reconnected")
	}

	// The grantee receives recovery data on its grant binding.
	cc, acd, err := dial(ctx, c, a, nodeA, transport.Control)
	if err != nil {
		t.Fatal(err)
	}
	cl, al, err := dial(ctx, c, a, nodeA, transport.Live)
	if err != nil {
		t.Fatal(err)
	}
	if err := al.Send(ctx, transport.Data, fsapi.UUID(granted.grant), fid(7), []byte("frame")); err != nil {
		t.Fatal(err)
	}
	if f, err := cl.Receive(ctx); err != nil || string(f.Body) != "frame" {
		t.Fatalf("recovery data: %v", err)
	}
	if err := al.Send(ctx, transport.Data, fid(0x76), fid(8), nil); err == nil {
		t.Fatal("designated sent data outside the grant binding")
	}
	if err := cc.Send(ctx, transport.Need, fsapi.UUID(granted.grant), fid(9), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := acd.Receive(ctx); err != nil {
		t.Fatalf("recovery report refused: %v", err)
	}
	// A protection acknowledgement from the grantee closes its session.
	if err := cc.Send(ctx, transport.Accepted, fsapi.UUID(granted.grant), fid(10), nil); err != nil {
		t.Fatal(err)
	}
	if err := closedNow(acd); err != nil {
		t.Fatalf("recovery-only peer acknowledged protection: %v", err)
	}
}

// closedNow requires c to be closed well inside the endpoint's 1 s idle
// timeout, so a session closed only by idleness does not count.
func closedNow(c *transport.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	f, err := c.Receive(ctx)
	switch {
	case err == nil:
		return fmt.Errorf("frame kind %d delivered", f.Kind)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("still open")
	}
	return nil
}

func sendUntilClosed(ctx context.Context, c *transport.Conn) error {
	for i := 0; ; i++ {
		if err := c.Send(ctx, transport.Ping, fsapi.UUID{}, fid(byte(0x80+i%64)), nil); err != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("barred peer's socket never closed")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// grantAt is active(rev) with one mirrored recovery-only grant to grantee.
func grantAt(t *testing.T, rev uint64, grantee byte) granted {
	t.Helper()
	act := active(rev)
	gb, gref, g := grant(t, act, ref(em.KindControl, byte(rev-1)), grantee)
	act.Grants = []em.ObjectRef{gref}
	b, _ := encode(t, act)
	m := mirror(coord.RecoveryPeer{Node: fid(grantee), Volumes: []fsapi.UUID{fid(0x11)}})
	return granted{policy: Policy{Minor: em.Minor20, Control: b, Objects: map[em.ObjectRef][]byte{gref: gb}, Mirror: m}, grant: g.Grant}
}

// TestLoopbackGrantAfterEmergency is review round 1 blocking item 1: the
// order a running node sees is normal, then emergency without a grant
// (every peer barred), then the admit. The grantee must connect and the
// barred peer must not, also after a newer registry install that has not
// been followed by another Install (non-blocking item a).
func TestLoopbackGrantAfterEmergency(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p := buildPolicies(t)
	gate := newAuthz(t, nodeA)
	a := endpoint(t, nodeA, 2, gate)
	b := endpoint(t, nodeB, 3, allowAll{})
	c := endpoint(t, nodeC, 4, allowAll{})
	for _, pol := range []Policy{p.normal, p.emergency} {
		if err := gate.Install(pol, a); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := dial(ctx, b, a, nodeA, transport.Control); err == nil {
		t.Fatal("barred B connected before its grant")
	}
	g8 := grantAt(t, 8, nodeB)
	if err := gate.Install(g8.policy, a); err != nil {
		t.Fatal(err)
	}
	bc, ac, err := dial(ctx, b, a, nodeA, transport.Control)
	if err != nil {
		t.Fatalf("grantee refused after its grant: %v", err)
	}
	if err := bc.Send(ctx, transport.Need, fsapi.UUID(g8.grant), fid(9), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ac.Receive(ctx); err != nil {
		t.Fatalf("grantee report refused: %v", err)
	}
	if _, _, err := dial(ctx, c, a, nodeA, transport.Control); err == nil {
		t.Fatal("barred C connected")
	}

	cfg := clusterConfig()
	cfg.Revision = 2
	r, err := cluster.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []*transport.Endpoint{a, b, c} {
		if err := e.InstallRegistry(r); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := dial(ctx, c, a, nodeA, transport.Control); err == nil {
		t.Fatal("barred C connected after a registry install without Install")
	}
	if err := gate.Install(g8.policy, a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dial(ctx, b, a, nodeA, transport.Control); err != nil {
		t.Fatalf("grantee refused after registry install and Install: %v", err)
	}
	if _, _, err := dial(ctx, c, a, nodeA, transport.Control); err == nil {
		t.Fatal("barred C connected after re-Install")
	}
}
