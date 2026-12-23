package normalnode

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/authz"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// socketNet runs the carrier world's sessions over real normal 3.0 socket
// sessions: one transport.Endpoint per node (Config.Normal, the node's
// normal-role Authorizer), dialled on loopback.
type socketNet struct {
	w         *simWorld
	carriers  [roles]*SessionCarrier
	endpoints [roles]*transport.Endpoint
	auths     [roles]*watchedAuth
	clusterID fsapi.UUID
	accept    func(ctx context.Context, y int) (*transport.Conn, error) // y's next control or live connection
}

func newSocketNet(t *testing.T, seed uint64, normal bool) *socketNet {
	t.Helper()
	return newSocketNetWith(t, seed, normal, func(int, *transport.Config) {})
}

// newSocketNetWith is newSocketNet with each node's Endpoint configuration
// edited before it is built.
func newSocketNetWith(t *testing.T, seed uint64, normal bool, edit func(m int, c *transport.Config)) *socketNet {
	t.Helper()
	w, mem := newCarrierWorld(t, seed, true)
	return newSocketNetOver(t, w, mem, normal, edit)
}

// newSocketNetOver is newSocketNetWith over a carrier world that has no
// authority yet.
func newSocketNetOver(t *testing.T, w *simWorld, mem *memNet, normal bool, edit func(m int, c *transport.Config)) *socketNet {
	t.Helper()
	w.install()
	s := &socketNet{w: w, carriers: mem.carriers, clusterID: w.authority.Cluster}
	s.accept = func(ctx context.Context, y int) (*transport.Conn, error) { return s.endpoints[y].Accept(ctx) }
	var nodes []cluster.Node
	for m, n := range w.nodes {
		nodes = append(nodes, cluster.Node{ID: n.launch.Node, Admission: cluster.Admitted, Addresses: []netip.Addr{loopback(m)}})
	}
	registry, err := cluster.New(cluster.Config{Cluster: s.clusterID, Revision: 1, Nodes: nodes})
	if err != nil {
		t.Fatal(err)
	}
	for m, n := range w.nodes {
		cfg := transport.Config{Registry: registry, Identity: n.identity(), Local: netip.AddrPortFrom(loopback(m), 0), Network: transport.TCP{},
			Limits: transport.Limits{Message: 1 << 20, Queue: 64, Bytes: 4 << 20, Operations: 64}, MaxConnections: 8, Timeout: 10 * time.Second,
			Authorizer: s.watch(m, n.r.Authorizer()), Normal: normal}
		edit(m, &cfg)
		e, err := transport.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close() })
		if err := e.Listen(t.Context()); err != nil {
			t.Fatal(err)
		}
		s.endpoints[m] = e
	}
	return s
}

func loopback(m int) netip.Addr { return netip.AddrFrom4([4]byte{127, 0, 1, byte(10 + m)}) }

// dial opens x's control and live connections to y and accepts them at y.
func (s *socketNet) dial(x, y int) (mine, theirs *SocketLink, err error) {
	ctx, cancel := context.WithTimeout(s.w.t.Context(), 10*time.Second)
	defer cancel()
	addr, err := s.endpoints[y].Address()
	if err != nil {
		return nil, nil, err
	}
	peer := s.w.nodes[y].launch.Node
	control, err := s.endpoints[x].Dial(ctx, peer, addr, transport.Control)
	if err != nil {
		return nil, nil, err
	}
	live, err := s.endpoints[x].Dial(ctx, peer, addr, transport.Live)
	if err != nil {
		return nil, nil, err
	}
	accepted := map[transport.Class]*transport.Conn{}
	for range 2 {
		c, err := s.accept(ctx, y)
		if err != nil {
			return nil, nil, err
		}
		accepted[c.Info().Class] = c
	}
	if mine, err = NewSocketLink(control, live); err == nil {
		theirs, err = NewSocketLink(accepted[transport.Control], accepted[transport.Live])
	}
	return mine, theirs, err
}

// open opens a socket session between x and y on both carriers and waits
// until both sides are READY.
func (s *socketNet) open(x, y int) (fsapi.UUID, *SocketLink) {
	t := s.w.t
	mine, theirs, err := s.dial(x, y)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.carriers[x].OpenSocket(t.Context(), s.clusterID, mine); err != nil {
		t.Fatal(err)
	}
	// x's manifest reaches y's socket reader, and y's Endpoint allows it,
	// before y opens: the handshake already bound the session in y's
	// Authorizer, so the Endpoint holds it for y's carrier instead of
	// denying it (the hold-until-Open contract). READY below shows it was
	// then delivered.
	s.auths[y].awaitManifest(t, sessionOfLink(mine))
	if err := s.carriers[y].OpenSocket(t.Context(), s.clusterID, theirs); err != nil {
		t.Fatal(err)
	}
	id := sessionOfLink(mine)
	s.await(fmt.Sprintf("session %d-%d READY", x, y), func() bool {
		return s.w.nodes[x].r.SessionReady(id) && s.w.nodes[y].r.SessionReady(id)
	})
	return id, mine
}

func (s *socketNet) await(what string, cond func() bool) { s.awaitWithin(20*time.Second, what, cond) }

func (s *socketNet) awaitWithin(d time.Duration, what string, cond func() bool) {
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			for i, c := range s.carriers {
				s.w.t.Logf("carrier %d: %v", i, c.LastError())
			}
			s.w.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// The SessionCarrier runs over the live socket Endpoint (task 135): manifests
// and READY travel as exact 3.0 envelopes on real normal sockets, so A-B and
// A-C become READY on both sides; C's READ_REQUEST reaches A over the live
// socket and is checked and dispatched there (A has no published cut yet, so
// it stays unanswered and the session stays READY); closing C's sockets
// closes the session at A.
func TestCarrierOverLiveSockets(t *testing.T) {
	for seed := uint64(31); seed <= 32; seed++ {
		s := newSocketNet(t, seed, true)
		s.open(roleA, roleB)
		ca, link := s.open(roleC, roleA)
		a, c := s.w.nodes[roleA], s.w.nodes[roleC]
		header, err := c.r.sessionHeader(ca)
		if err != nil {
			t.Fatal(err)
		}
		v := s.w.authority.Volumes[0].Volume
		name := "x"
		read := record.ReadRequest{Kind: 1, Read: sim.UUID(seed, "read"), Volume: v, View: s.w.view, Object: record.ObjectID{Home: v, Allocation: sim.UUID(1, "root")}, Name: &name,
			Credentials: record.Credentials{UID: roleOwner.UID, GID: roleOwner.GID}}
		if err := s.carriers[roleC].Control(t.Context(), a.launch, record.NormalControl{Header: header, Payload: read}); err != nil {
			t.Fatal(err)
		}
		s.await("A's read refusal", func() bool {
			err := s.carriers[roleA].LastError()
			return err != nil && strings.Contains(err.Error(), "read refused")
		})
		if !a.r.SessionReady(ca) {
			t.Fatal("a refused read closed the socket session")
		}
		_ = link.Close()
		s.await("A closing C's session", func() bool { return !a.r.SessionReady(ca) })
	}
}

// A session Replication closes (here at A) closes its sockets (the carrier's
// forget hook), so the peer's session ends too.
func TestCarrierClosedSessionClosesSockets(t *testing.T) {
	s := newSocketNet(t, 35, true)
	s.open(roleA, roleB)
	ac, _ := s.open(roleA, roleC)
	s.w.nodes[roleA].r.CloseSession(ac)
	// well inside the transport's 10 s idle-read expiry, which would end it
	// anyway
	s.awaitWithin(2*time.Second, "C's session ended with A's sockets", func() bool { return !s.w.nodes[roleC].r.SessionReady(ac) })
}

// A session refused at Open closes its sockets, and a carrier's Close stops
// its socket readers and closes their sessions.
func TestCarrierSocketRefusalAndClose(t *testing.T) {
	s := newSocketNet(t, 33, true)
	ab, _ := s.open(roleA, roleB)
	mine, theirs, err := s.dial(roleC, roleB)
	if err != nil {
		t.Fatal(err)
	}
	other := s.clusterID
	other[0] ^= 1
	if err := s.carriers[roleC].OpenSocket(t.Context(), other, mine); err == nil {
		t.Fatal("a session of another cluster opened")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := theirs.control.Receive(ctx); err == nil {
		t.Fatal("the refused session's sockets stayed open")
	}
	if err := s.carriers[roleA].Close(); err != nil {
		t.Fatal(err)
	}
	s.await("A's sessions closed with its carrier", func() bool { return !s.w.nodes[roleA].r.SessionReady(ab) })
}

// Without Config.Normal the Endpoint offers no 3.0 capability: a 1.0 control
// connection is no socket link.
func TestSocketLinkNeedsNormalSession(t *testing.T) {
	s := newSocketNet(t, 34, false)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	addr, err := s.endpoints[roleB].Address()
	if err != nil {
		t.Fatal(err)
	}
	control, err := s.endpoints[roleA].Dial(ctx, s.w.nodes[roleB].launch.Node, addr, transport.Control)
	if err != nil {
		t.Fatal(err)
	}
	if control.NormalDescriptor() != nil {
		t.Fatal("a default endpoint negotiated the normal capability")
	}
	if _, err := NewSocketLink(control, nil); err == nil {
		t.Fatal("a 1.0 connection became a socket link")
	}
	if _, err := NewSocketLink(nil, nil); err == nil {
		t.Fatal("a link without a control connection")
	}
}

func sessionOfLink(l *SocketLink) fsapi.UUID { return l.control.Info().Session }

// watchedAuth is a node's normal-role Authorizer as its Endpoint sees it. It
// records every inbound SessionManifest the Endpoint allowed, by session, so
// a test can wait until a peer's manifest was read and checked by the
// transport (which happens before the frame is handed to any reader).
type watchedAuth struct {
	*authz.Authorizer
	mu        sync.Mutex
	manifests map[fsapi.UUID]bool
	seen      chan struct{}
	older     bool // refuses placement summaries, as software before W6 does
}

func (s *socketNet) watch(m int, a *authz.Authorizer) *watchedAuth {
	s.auths[m] = &watchedAuth{Authorizer: a, manifests: map[fsapi.UUID]bool{}, seen: make(chan struct{}, 1)}
	return s.auths[m]
}

func (w *watchedAuth) Check(peer cluster.Identity, f transport.Frame, d transport.Direction) error {
	err := w.Authorizer.Check(peer, f, d)
	if err != nil || d != transport.Incoming || f.Kind != transport.NormalControl {
		return err
	}
	if c, decodeErr := record.DecodeControl(f.Body); decodeErr == nil {
		if _, ok := c.Payload.(record.SessionManifest); ok {
			w.mu.Lock()
			w.manifests[f.Session] = true
			w.mu.Unlock()
			select {
			case w.seen <- struct{}{}:
			default:
			}
		}
		if _, ok := c.Payload.(record.PlacementSummary); ok && w.older {
			return errors.New("unknown control kind")
		}
	}
	return nil
}

// awaitManifest waits until the Endpoint allowed an inbound manifest on
// session.
func (w *watchedAuth) awaitManifest(t *testing.T, session fsapi.UUID) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		w.mu.Lock()
		ok := w.manifests[session]
		w.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-w.seen:
		case <-timeout:
			t.Fatal("the peer's manifest never reached the transport")
		}
	}
}
