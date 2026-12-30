package transport

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/secevent"
)

// Direction distinguishes incoming claims from outgoing authorization checks.
type Direction uint8

const (
	Incoming Direction = iota + 1
	Outgoing
)

// Authorizer validates every stream message against installed protocol state,
// exact binding/history/authority, roles, readiness and retained evidence. It must
// be concurrency safe, bounded and nonblocking. No implementation means deny.
// Authentication alone never grants stream or workload rights.
type Authorizer interface {
	Check(cluster.Identity, Frame, Direction) error
}

// Negotiator is the optional normal 3.0 capability hook of an Authorizer. The
// Endpoint advertises only what the installed Authorizer offers and passes each
// peer descriptor, with the authenticated peer identity and current session, to
// Negotiate. An Authorizer without it has no normal capability. Negotiation binds
// a session; it grants no readiness and never imports a predecessor's state.
type Negotiator interface {
	Advertise() ([]byte, error)
	Negotiate(peer cluster.Identity, session fsapi.UUID, descriptor []byte) error
}

// Config supplies fixed addresses and finite transport resources. Ports may be
// zero only for a local disposable listener. Identity must come from a held
// durable cluster.Lifetime in a normal node; use normalnode.Start to enforce it.
type Config struct {
	Registry       *cluster.Registry
	Identity       cluster.Identity
	Local          netip.AddrPort
	Network        Network
	Limits         Limits
	MaxConnections int
	Timeout        time.Duration
	Authorizer     Authorizer
	// Clock and Random are injectable deterministic fixture dependencies. Nil uses
	// wall time and cryptographic randomness respectively.
	Clock  Clock
	Random io.Reader
	// Normal turns on normal 3.0 sessions (task 135, R11; off by default):
	// the control greeting exchanges the Authorizer's advertised HFSNCAP
	// descriptor and every later frame is a 3.0 envelope. It requires an
	// Authorizer that is a Negotiator. Unset, the Endpoint speaks protocol 1.0
	// only and offers no normal capability, whatever its Authorizer offers.
	Normal bool
	// VersionGate adds exact EM08 negotiation for legacy and normal sessions.
	// Reserved E2 and takeover sessions cannot use this gate.
	VersionGate bool
	// VersionRefused receives classified greeting refusals outside the
	// Endpoint lock. It must not block or call back into the Endpoint.
	VersionRefused func(compat.Refusal)
	// Takeover adds the takeover session beside the normal one (takeover.go; ad5, T6; off by
	// default). It needs Normal and messages of 1 MiB. Unset, the Endpoint refuses its greeting.
	Takeover bool
	// SecurityEvents optionally receives one bounded event per denied stream
	// frame or refused normal negotiation (EM22), and per connection that is refused
	// for its address or for what came in its handshake (o15). Nil discards them; the hook
	// never changes a decision and is called outside the Endpoint lock.
	SecurityEvents secevent.Hook
}

// Endpoint owns sockets, not retained replication evidence or serving rights.
// Its registry and identity are fixed except for explicit registry replacement.
// Close drains all transport goroutines before returning.
type dialAttempt struct {
	peer     fsapi.UUID
	class    Class
	takeover bool
	cancel   context.CancelFunc
}

type Endpoint struct {
	versions      *compat.Binder // one fixed protocol per endpoint, under mu
	dials         map[*dialAttempt]bool
	incarnations  map[fsapi.UUID]fsapi.UUID
	returns       map[fsapi.UUID]bool         // AnyLaunch is for it
	past          map[fsapi.UUID][]fsapi.UUID // launches of a peer that a takeover proved to be over
	mu            sync.Mutex
	cfg           Config
	listener      net.Listener
	conns         map[*Conn]bool
	sessions      map[fsapi.UUID]*session
	revoked       map[fsapi.UUID]bool
	takeovers     map[takeoverKey]*Conn // never in sessions, whose rules are others
	accepted      chan *Conn
	takeoversIn   chan *Conn
	done          chan struct{}
	closed        bool
	workers       sync.WaitGroup
	closeOnce     sync.Once
	pendingDials  int
	pendingFrom   map[netip.Addr]int
	networkCtx    context.Context
	cancelNetwork context.CancelFunc
}
type session struct {
	id, peerInc fsapi.UUID
	control     *Conn
	normal      *NormalCapability // negotiated on control; nil for 1.0
}

// New validates all policy before opening any socket. It starts no listener.
func New(cfg Config) (*Endpoint, error) {
	if cfg.Clock == nil {
		cfg.Clock = wallClock{}
	}
	if cfg.Registry == nil || cfg.Network == nil || !cfg.Identity.Incarnation.Valid() || cfg.Identity.Cluster != cfg.Registry.Cluster() || !validAddress(cfg.Local, true) || !cfg.Limits.valid() || cfg.MaxConnections < 1 || cfg.MaxConnections > 128 || uint64(cfg.MaxConnections)*cfg.Limits.Bytes > 128<<20 || cfg.Timeout <= 0 || cfg.Timeout > time.Minute {
		return nil, fmt.Errorf("invalid transport configuration")
	}
	if err := cfg.Registry.CheckPeer(cfg.Identity.Cluster, cfg.Identity.Node, cfg.Local.Addr()); err != nil {
		return nil, err
	}
	if _, ok := cfg.Authorizer.(Negotiator); cfg.Normal && (!ok || cfg.Limits.Message < HeaderSize+normalGreetingSize) {
		return nil, fmt.Errorf("normal endpoint needs a Negotiator and limits that carry the normal greeting")
	}
	if cfg.VersionGate && cfg.Takeover {
		return nil, fmt.Errorf("version gate does not support takeover sessions")
	}
	if cfg.Takeover && (!cfg.Normal || cfg.Limits.Message < minTakeoverMessage) {
		return nil, fmt.Errorf("takeover sessions need a normal endpoint and messages of 1 MiB")
	}
	networkCtx, cancelNetwork := context.WithCancel(context.Background())
	return &Endpoint{dials: make(map[*dialAttempt]bool), incarnations: make(map[fsapi.UUID]fsapi.UUID), returns: make(map[fsapi.UUID]bool), past: make(map[fsapi.UUID][]fsapi.UUID), networkCtx: networkCtx, cancelNetwork: cancelNetwork, cfg: cfg, conns: make(map[*Conn]bool), sessions: make(map[fsapi.UUID]*session), revoked: make(map[fsapi.UUID]bool), pendingFrom: make(map[netip.Addr]int), takeovers: make(map[takeoverKey]*Conn), accepted: make(chan *Conn, cfg.MaxConnections), takeoversIn: make(chan *Conn, cfg.MaxConnections), done: make(chan struct{})}, nil
}

// Listen binds only the configured address. Failed binds have no fallback.
func (e *Endpoint) Listen(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.listener != nil {
		return fmt.Errorf("endpoint closed or already listening")
	}
	listenCtx, cancel := e.cfg.Clock.WithTimeout(ctx, e.cfg.Timeout)
	defer cancel()
	l, err := e.cfg.Network.Listen(listenCtx, e.cfg.Local)
	if err != nil {
		return err
	}
	addr, err := observed(l.Addr())
	if err != nil || addr.Addr() != e.cfg.Local.Addr() || (e.cfg.Local.Port() != 0 && addr.Port() != e.cfg.Local.Port()) {
		_ = l.Close()
		return fmt.Errorf("network changed pinned listener")
	}
	e.listener = l
	e.workers.Add(1)
	go e.acceptLoop(l)
	return nil
}

// Address returns the actual pinned listener, including an assigned test port.
func (e *Endpoint) Address() (netip.AddrPort, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.listener == nil {
		return netip.AddrPort{}, fmt.Errorf("endpoint is not listening")
	}
	return observed(e.listener.Addr())
}

// Accept returns the next fully authenticated connection. Stream traffic is
// still denied until the caller's Authorizer approves its exact binding.
func (e *Endpoint) Accept(ctx context.Context) (*Conn, error) { return e.next(ctx, e.accepted) }

func (e *Endpoint) next(ctx context.Context, from <-chan *Conn) (*Conn, error) {
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-e.done:
			return nil, net.ErrClosed
		case c := <-from:
			if e.current(c) {
				return c, nil
			}
		}
	}
}

// Dial authenticates a fresh socket to an exact approved node address. A control
// session must already exist for live/bulk connections; no data socket enrolls it.
func (e *Endpoint) Dial(ctx context.Context, peer fsapi.UUID, remote netip.AddrPort, class Class) (*Conn, error) {
	return e.dial(ctx, peer, remote, class, false)
}

func (e *Endpoint) dial(ctx context.Context, peer fsapi.UUID, remote netip.AddrPort, class Class, takeover bool) (*Conn, error) {
	if class < Control || class > Bulk || !validAddress(remote, false) {
		return nil, fmt.Errorf("invalid class or remote address")
	}
	e.mu.Lock()
	if e.closed || e.revoked[peer] {
		e.mu.Unlock()
		return nil, net.ErrClosed
	}
	if err := e.cfg.Registry.CheckPeer(e.cfg.Identity.Cluster, peer, remote.Addr()); err != nil {
		e.mu.Unlock()
		return nil, err
	}
	if err := e.dialPlaceLocked(peer, takeover); err != nil {
		e.mu.Unlock()
		return nil, err
	}
	dialCtx, cancel := e.cfg.Clock.WithTimeout(ctx, e.cfg.Timeout)
	attempt := &dialAttempt{peer, class, takeover, cancel}
	e.dials[attempt] = true
	if !takeover {
		e.pendingDials++
	}
	e.workers.Add(1)
	local, network, networkCtx := e.cfg.Local, e.cfg.Network, e.networkCtx
	e.mu.Unlock()
	defer func() { e.mu.Lock(); e.endDialLocked(attempt); e.mu.Unlock(); e.workers.Done() }()
	defer cancel()
	stopCancel := context.AfterFunc(networkCtx, cancel)
	defer stopCancel()
	raw, err := network.Dial(dialCtx, local, remote)
	if err != nil {
		return nil, err
	}
	return e.authenticateDial(dialCtx, raw, peer, remote, class, takeover)
}

// authenticateDial checks the dialled socket's pinned destination, then
// runs the dialer's handshake (offering the normal capability on a normal
// Endpoint's control connection) and starts its reader.
func (e *Endpoint) authenticateDial(ctx context.Context, raw net.Conn, peer fsapi.UUID, remote netip.AddrPort, class Class, takeover bool) (*Conn, error) {
	actual, err := observed(raw.RemoteAddr())
	if err != nil || actual != remote {
		_ = raw.Close()
		return nil, fmt.Errorf("network changed pinned destination")
	}
	place := placeNormal
	if takeover {
		place = placeTakeover
	}
	c, err := e.attach(raw, true, place)
	if err != nil {
		return nil, err
	}
	if takeover {
		c.normal.Store(&takeoverSession)
	} else if err := e.offerNormal(c, class); err != nil {
		_ = c.Close()
		return nil, err
	}
	if err := e.handshake(ctx, c, peer, class, true); err != nil {
		e.tellsOfHandshake(err, remote.Addr(), Outgoing)
		_ = c.Close()
		return nil, err
	}
	e.startReader(c)
	return c, nil
}

// Revoke immediately denies new sockets and closes every queued/active class for
// this node. Installing a newer registry explicitly resets local revocations.
func (e *Endpoint) Revoke(peer fsapi.UUID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.revoked[peer] = true
	e.closePeerLocked(peer, true)
}

// ExpectIncarnation installs an externally reconciled peer-lifetime expectation
// and invalidates its old sockets. It cannot fence a daemon or certify retention.
// A changed UUID never replaces this expectation merely by arriving on TCP.
func (e *Endpoint) ExpectIncarnation(peer, incarnation fsapi.UUID) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	n, ok := e.cfg.Registry.Node(peer)
	if e.closed || !ok || n.Admission != cluster.Admitted || !incarnation.Valid() {
		return fmt.Errorf("invalid peer incarnation expectation")
	}
	e.closePeerLocked(peer, false)
	e.incarnations[peer] = incarnation
	return nil
}

// ForgetIncarnation drops the expectation of peer that c left, once c has ended, so that
// another launch may greet. It is for an endpoint whose Negotiator alone decides which
// launch it takes, as that of a restart does; no other endpoint may use it.
func (e *Endpoint) ForgetIncarnation(c *Conn) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c.stopped() && e.incarnations[c.peer] == c.peerInc {
		delete(e.incarnations, c.peer)
	}
}

// AnyLaunch ends the expectation of peer and its sockets. From here on the endpoint takes any launch of it but the one that was
// expected until now, one at a time: a session holds the launch it is of, and the next launch comes when that session has ended.
// It is for a node that has no right under the authority of this endpoint, whose launch before was proven to have stopped.
func (e *Endpoint) AnyLaunch(peer fsapi.UUID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.returns[peer] || e.closed {
		return
	}
	e.closePeerLocked(peer, false)
	e.returns[peer] = true
	e.past[peer] = append(e.past[peer], e.incarnations[peer])
	delete(e.incarnations, peer)
}

// OnlyLaunch ends AnyLaunch for peer, which has a role again under the authority of this endpoint, with launch. It changes nothing for a peer
// that AnyLaunch was not for, and leaves the sessions of launch as they are. If that one is lost too, AnyLaunch is for it anew.
func (e *Endpoint) OnlyLaunch(peer, launch fsapi.UUID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.returns[peer] || e.closed || !launch.Valid() {
		return
	}
	delete(e.returns, peer)
	if e.incarnations[peer] != launch {
		e.closePeerLocked(peer, false)
		e.incarnations[peer] = launch
	}
}

// NamesLaunch is for a peer with a role under the authority that this endpoint begins to serve, which names launch. It is OnlyLaunch, and it
// also replaces another launch that was expected until now: such a peer was started again in the middle of the takeover, after a session
// under the authority before. That one never comes back. A peer that never greeted gets the expectation too, or an old launch could be first.
func (e *Endpoint) NamesLaunch(peer, launch fsapi.UUID) {
	e.OnlyLaunch(peer, launch)
	e.mu.Lock()
	defer e.mu.Unlock()
	if was := e.incarnations[peer]; !e.closed && launch.Valid() && was != launch {
		e.closePeerLocked(peer, false)
		e.past[peer] = append(e.past[peer], was)
		e.incarnations[peer] = launch
	}
}

// expectsLocked says whether launch is one that peer may greet with.
func (e *Endpoint) expectsLocked(peer, launch fsapi.UUID) bool {
	if slices.Contains(e.past[peer], launch) {
		return false
	}
	if e.returns[peer] {
		if e.endStoppedLocked(peer); e.sessions[peer] == nil {
			return true
		}
	}
	want := e.incarnations[peer]
	return !want.Valid() || want == launch
}

// InstallRegistry atomically invalidates all sessions, queued traffic and pending
// handshakes. Only a strictly newer snapshot of this cluster is accepted.
func (e *Endpoint) InstallRegistry(r *cluster.Registry) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || r == nil || r.Cluster() != e.cfg.Identity.Cluster || r.Revision() <= e.cfg.Registry.Revision() {
		return fmt.Errorf("invalid registry replacement")
	}
	if err := r.CheckPeer(r.Cluster(), e.cfg.Identity.Node, e.cfg.Local.Addr()); err != nil {
		return err
	}
	e.cancelNetwork()
	e.networkCtx, e.cancelNetwork = context.WithCancel(context.Background())
	for c := range e.conns {
		c.stop()
	}
	e.clearSessionsLocked()
	e.takeovers = make(map[takeoverKey]*Conn)
	e.revoked = make(map[fsapi.UUID]bool)
	e.cfg.Registry = r
	return nil
}

// RegistryRevision is that of the registry installed now, also after Close.
func (e *Endpoint) RegistryRevision() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg.Registry.Revision()
}

// Close closes the listener and sockets and drains transport workers. It never
// discards retained acceptance obligations, selects history, or implies abort.
func (e *Endpoint) Close() error {
	e.closeOnce.Do(func() {
		e.mu.Lock()
		e.closed = true
		e.cancelNetwork()
		close(e.done)
		if e.listener != nil {
			_ = e.listener.Close()
		}
		for c := range e.conns {
			c.stop()
		}
		e.clearSessionsLocked()
		e.takeovers = make(map[takeoverKey]*Conn)
		e.mu.Unlock()
		e.workers.Wait()
	})
	return nil
}

// attach takes raw into the Endpoint. reserved is a dial, whose place was counted before.
func (e *Endpoint) attach(raw net.Conn, reserved bool, place connPlace) (*Conn, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	local, err := observed(raw.LocalAddr())
	pending := e.pendingDials
	if reserved {
		pending--
	}
	if e.closed || err != nil || local.Addr() != e.cfg.Local.Addr() || place == placeNormal && e.normalConnsLocked()+pending >= e.cfg.MaxConnections {
		_ = raw.Close()
		return nil, fmt.Errorf("closed, unpinned or full endpoint")
	}
	limits := e.cfg.Limits
	if place == placeTakeover {
		limits = takeoverLimits
	}
	c := newConn(e, raw, limits, e.cfg.Timeout)
	c.place, c.dialled = place, reserved
	e.conns[c] = true
	e.workers.Add(1)
	go c.writeLoop()
	return c, nil
}

// maxPendingPerSource bounds unauthenticated accepted handshakes from one
// observed address: one per connection class, so a flooding source cannot
// hold the slots another admitted node needs (EM23, SEC07).
const maxPendingPerSource = 3

func (e *Endpoint) acceptLoop(l net.Listener) {
	defer e.workers.Done()
	for {
		raw, err := l.Accept()
		if err != nil {
			return
		}
		src, ok := e.admitSource(raw)
		if !ok {
			_ = raw.Close()
			continue
		}
		place := placeNormal
		if e.cfg.Takeover {
			place = placeUnknown // its first frame tells; admitSource bounds these
		}
		c, err := e.attach(raw, false, place)
		if err != nil {
			e.releaseSource(src)
			continue
		}
		e.mu.Lock()
		if e.closed {
			e.mu.Unlock()
			_ = c.Close()
			e.releaseSource(src)
			return
		}
		e.workers.Add(1)
		e.mu.Unlock()
		go e.acceptHandshake(c, src)
	}
}

// admitSource reserves a pending-handshake slot for an observed source that
// an admitted, unrevoked node owns. Any other source is refused before it
// takes a connection slot; the handshake still checks the claimed identity.
func (e *Endpoint) admitSource(raw net.Conn) (netip.Addr, bool) {
	addr, err := observed(raw.RemoteAddr())
	if err != nil {
		return netip.Addr{}, false
	}
	src := addr.Addr()
	event := secevent.Event{Cluster: e.cfg.Identity.Cluster, Source: secevent.SourceOf(src), Direction: uint8(Incoming)}
	e.mu.Lock()
	owner, ok := e.cfg.Registry.AdmittedAt(src)
	switch {
	case !ok || e.revoked[owner]:
		event.Reason = secevent.TransportSourceRefused
	case e.pendingFrom[src] >= e.pendingPerSource():
		event.Reason = secevent.TransportSourceBusy
	default:
		e.pendingFrom[src]++
	}
	event.Peer = owner
	hook := e.cfg.SecurityEvents
	e.mu.Unlock()
	if event.Reason != 0 {
		hook.Emit(event)
		return netip.Addr{}, false
	}
	return src, true
}

func (e *Endpoint) releaseSource(src netip.Addr) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pendingFrom[src]--; e.pendingFrom[src] <= 0 {
		delete(e.pendingFrom, src)
	}
}

func (e *Endpoint) acceptHandshake(c *Conn, src netip.Addr) {
	defer e.workers.Done()
	ctx, cancel := e.cfg.Clock.WithTimeout(context.Background(), e.cfg.Timeout)
	defer cancel()
	if e.cfg.Normal {
		c.offer, _ = e.normalCapability() // none offered: only 1.0 decodes
		c.unready = c.offer == nil
	}
	c.offerTakeover = e.cfg.Takeover
	err := e.handshake(ctx, c, fsapi.UUID{}, 0, false)
	e.releaseSource(src)
	if err != nil {
		e.tellsOfHandshake(err, src, Incoming)
		_ = c.Close()
		return
	}
	e.startReader(c)
	to := e.accepted
	if c.place == placeTakeover {
		to = e.takeoversIn
	}
	select {
	case to <- c:
	case <-e.done:
		_ = c.Close()
	case <-c.done:
	}
}
func (e *Endpoint) current(c *Conn) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.currentLocked(c)
}
func (e *Endpoint) currentLocked(c *Conn) bool {
	if c.place == placeTakeover {
		return !e.closed && !e.revoked[c.peer] && e.conns[c] && e.takeovers[c.takeoverKey()] == c && !c.stopped()
	}
	s := e.sessions[c.peer]
	return !e.closed && !e.revoked[c.peer] && e.conns[c] && s != nil && s.id == c.session && s.peerInc == c.peerInc && !c.stopped()
}
func (e *Endpoint) detach(c *Conn) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.conns, c)
	if c.place == placeTakeover {
		if e.takeovers[c.takeoverKey()] == c {
			delete(e.takeovers, c.takeoverKey())
		}
		return
	}
	if s := e.sessions[c.peer]; s != nil && s.control == c {
		e.endSessionLocked(c.peer, s)
	}
}

// endStoppedLocked ends peer's session if its control connection has stopped and is only not
// detached yet: its writer goroutine does that when it runs next. Such a session is no
// duplicate, and must not refuse the one that follows it.
func (e *Endpoint) endStoppedLocked(peer fsapi.UUID) {
	if s := e.sessions[peer]; s != nil && s.control.stopped() {
		e.endSessionLocked(peer, s)
	}
}

// endSessionLocked ends the session s of peer with its connections and the dials of live and
// bulk ones. A control connection that is being opened is of the session after it, and goes
// on; a live or bulk one in its handshake finds its session gone at its install.
func (e *Endpoint) endSessionLocked(peer fsapi.UUID, s *session) {
	e.removeSessionLocked(peer)
	for attempt := range e.dials {
		if attempt.peer == peer && attempt.class != Control {
			attempt.cancel()
		}
	}
	for c := range e.conns {
		if c.peer == peer && c.session == s.id {
			c.stop()
		}
	}
}

// closePeerLocked ends everything of peer, also what is being opened; its takeover sessions
// only if takeovers is set.
func (e *Endpoint) closePeerLocked(peer fsapi.UUID, takeovers bool) {
	e.removeSessionLocked(peer)
	for attempt := range e.dials {
		if attempt.peer == peer && (takeovers || !attempt.takeover) {
			attempt.cancel()
		}
	}
	for c := range e.conns {
		if c.peer == peer && (takeovers || c.place != placeTakeover) {
			c.stop()
		}
	}
}
func (e *Endpoint) authorize(c *Conn, f Frame, d Direction) error {
	e.mu.Lock()
	valid := e.currentLocked(c)
	a, hook := e.cfg.Authorizer, e.cfg.SecurityEvents
	e.mu.Unlock()
	if !valid {
		if c.place == placeTakeover && d == Incoming && c.checkStep(f, d) != nil { // it was read, so it is told (C82)
			e.tellsOfMessage(c, f.Kind)
		}
		return net.ErrClosed
	}
	if f.Kind == Hello || f.Kind == HelloOK {
		if d == Incoming {
			e.tellsOfMessage(c, f.Kind)
		}
		return fmt.Errorf("handshake on established connection")
	}
	if c.place == placeTakeover {
		if err := c.checkStep(f, d); err != nil {
			hook.Emit(e.securityEvent(secevent.TransportStreamDenied, c, f.Kind, d))
			return err
		}
	} else if f.Kind >= OpenStream && f.Kind <= StatusReply || f.Kind == NormalControl || f.Kind == Frontend {
		if a == nil {
			hook.Emit(e.securityEvent(secevent.TransportStreamDenied, c, f.Kind, d))
			return fmt.Errorf("stream authorization unavailable")
		}
		if err := a.Check(cluster.Identity{Cluster: e.cfg.Identity.Cluster, Node: c.peer, Incarnation: c.peerInc}, f, d); err != nil {
			hook.Emit(e.securityEvent(secevent.TransportStreamDenied, c, f.Kind, d))
			return fmt.Errorf("stream denied: %w", err)
		}
	}
	if !e.current(c) {
		return net.ErrClosed
	}
	return nil
}

// AdvertiseNormal returns the exact HFSNCAP descriptor the installed Authorizer
// offers. Without a Negotiator the Endpoint offers no normal capability.
func (e *Endpoint) AdvertiseNormal() ([]byte, error) {
	e.mu.Lock()
	n, ok := e.cfg.Authorizer.(Negotiator)
	e.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("normal capability unavailable")
	}
	return n.Advertise()
}

// NegotiateNormal hands a peer's HFSNCAP descriptor for c's current session to
// the installed Negotiator. A stale or closed connection, or no Negotiator, fails.
func (e *Endpoint) NegotiateNormal(c *Conn, descriptor []byte) error {
	e.mu.Lock()
	valid := e.currentLocked(c)
	n, ok := e.cfg.Authorizer.(Negotiator)
	hook := e.cfg.SecurityEvents
	e.mu.Unlock()
	if !valid {
		return net.ErrClosed
	}
	if e.cfg.VersionGate && (!e.cfg.Normal || !bytes.Equal(c.NormalDescriptor(), descriptor)) {
		return compat.ErrRebind
	}
	if !ok {
		return fmt.Errorf("normal capability unavailable")
	}
	if err := n.Negotiate(cluster.Identity{Cluster: e.cfg.Identity.Cluster, Node: c.peer, Incarnation: c.peerInc}, c.session, descriptor); err != nil {
		hook.Emit(e.securityEvent(secevent.TransportNegotiationRefused, c, 0, 0))
		return fmt.Errorf("normal capability refused: %w", err)
	}
	if !e.current(c) {
		return net.ErrClosed
	}
	return nil
}

// securityEvent names only the authenticated peer of c, never frame contents.
// The cluster is fixed for an Endpoint's lifetime.
func (e *Endpoint) securityEvent(r secevent.Reason, c *Conn, k Kind, d Direction) secevent.Event {
	return secevent.Event{Reason: r, Cluster: e.cfg.Identity.Cluster, Peer: c.peer, PeerIncarnation: c.peerInc, Kind: uint16(k), Direction: uint8(d)}
}

func (e *Endpoint) startReader(c *Conn) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.currentLocked(c) {
		c.stop()
		return
	}
	e.workers.Add(1)
	go c.readLoop()
}
