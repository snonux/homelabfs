package nfsfront

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Config selects one served volume and the admitted clients. The zero value
// is off: New refuses it, and nothing listens or runs.
type Config struct {
	// Enabled must be set explicitly; the NFS front end is off by default.
	Enabled bool
	// Service is the filesystem the front end calls; it owns all state.
	Service fsapi.Filesystem
	// Relay, instead of Service, hands every call on the volume to the front
	// end of another node (relay.go). Lab only.
	Relay Relayer
	// ObjectMode selects the whole-volume M1 subset (object.go). The
	// service must support operations by object, without open handles or
	// references, and a successful Sync must cover the published change.
	// Serve refuses this mode unless ObjectObserver is also set.
	ObjectMode bool
	// ObjectObserver opts into the single-connection, uncached M1 lab RPC
	// protocol (object_observe.go). It must share the publication gate with
	// the service. Only that gate can confirm release of a whole RPC.
	ObjectObserver ObjectObserver
	// FinalRefusal tells a refusal that cannot end by itself (a blocked
	// volume) from one that ends by itself (task 565); pass the
	// *fsservice.Service. It is a field, not found by type assertion on
	// Service, so a wrapper around Service cannot drop it (task 765). Outside
	// tests New refuses a configuration without it: Unavailable would then
	// answer NFS3ERR_JUKEBOX forever on a blocked volume.
	FinalRefusal FinalRefuser
	// Volume and Root identify the exported volume and its root directory.
	Volume fsapi.UUID
	Root   fsapi.ObjectID
	// Generation is the recovery generation of a volume of the distributed
	// core. Every file handle then carries it, and one without it or with
	// another is stale (mount.go). It never changes while the server lives: a
	// takeover keeps it, and a rollback starts other daemons. Zero, as for a
	// single node, keeps the layout without it.
	Generation fsapi.UUID
	// IOBytes is the largest READ or WRITE payload the service admits.
	IOBytes int
	// Clients lists the only source addresses admitted. It must not be empty.
	Clients []netip.Addr
	// AllowUnreservedPorts admits client source ports of 1024 and above
	// for tests and the M1 lab client. Kernel clients use reserved ports.
	AllowUnreservedPorts bool
	// MaxConnections bounds concurrent client connections (default 4,
	// exactly one with ObjectObserver).
	MaxConnections int
	// IdleTimeout closes a connection that starts no call for this long
	// (default DefaultIdleTimeout). A kernel client reconnects on its own.
	IdleTimeout time.Duration
	// RecordTimeout bounds receiving one call once it has started, and
	// sending one reply (default DefaultRecordTimeout). Together with
	// IdleTimeout, stalled admitted connections cannot hold every slot.
	RecordTimeout time.Duration
	// DuplicateCacheEntries bounds the duplicate request cache (drc.go);
	// zero means DefaultDuplicateCacheEntries. The observed lab profile
	// requires zero and disables the cache.
	DuplicateCacheEntries int
	// Trace, if set, receives one JSON line per connection, call and reply
	// (trace.go). For debugging only; nil logs nothing.
	Trace io.Writer
	// Authority gates every call that reads or changes the volume (NFS4).
	// Nil keeps the NFS1 single-node behaviour: the server serves under its
	// own fixed authority. The daemon wiring (NFS5) passes its own.
	Authority *Authority
	// Claim, if set, also gates every such call on the view's stage record
	// and claim (claim.go, task pa5); it needs an Authority. Nil adds no
	// gate, as in the daemon today.
	Claim ClaimSource
	// IdleRelease drops a kept service reference whose handle was not used
	// for this long (refs.go, task 265); zero means DefaultIdleRelease, and
	// a set value must be at least one second.
	IdleRelease time.Duration
	// References bounds the kept service lookup references; beyond it the
	// least recently used one without a call in flight is dropped. Zero
	// means DefaultReferences. Keep it below the service's Limits.Lookups.
	References int
	// OpenHandles bounds the cached service open handles (opencache.go,
	// task h55); beyond it the least recently used one is released. Zero
	// means DefaultOpenHandles, a negative value caches none (one handle per
	// call). Keep it below the service's Limits.Handles.
	OpenHandles int
	// View limits what this server exports (view.go, task oa5). The zero
	// value is the whole volume, read-write.
	View View
	// UnpinnedReads takes the references of LOOKUP and READ without a durable
	// pin (task 3d5), so reading uses up none of the volume's history. The
	// references are kept in memory alone. It is safe while no reference of
	// this front end outlives the service's serving generation; a live handover
	// or a second node that serves these reads would have to turn it off. Off
	// by default.
	UnpinnedReads bool
	// Shared says that clients of another node change this volume too. Then no
	// reply may let a client's cache keep what such a change made old: that of
	// a change has no attributes of the file or directory that it changed (wcc),
	// and a READ's are not newer than its data. Off by
	// default; the client then reads again more often.
	Shared bool
}

// Connection deadlines used when Config leaves them zero.
const (
	DefaultIdleTimeout   = 6 * time.Minute
	DefaultRecordTimeout = 30 * time.Second
)

// Server answers NFSv3 and MOUNT v3 over TCP for one volume. It keeps no
// filesystem state of its own: file handles carry stable object identities.
type Server struct {
	c        Config
	auth     *Authority
	verifier [8]byte
	slots    chan struct{}
	cookies  cookieTable   // READDIR cookies (NFS2, readdir.go)
	leaked   atomic.Uint64 // references settle could not drop (namespace.go)
	counters counters      // read-only observation (stats.go)
	refs     *refTable     // kept service references (refs.go)
	edges    edgeTable     // where objects were seen, for a subtree view (confine.go)
	moves    *sync.RWMutex // shared by a ViewSet with a subtree view, else nil (confine.go)
	idleOnce sync.Once

	mu            sync.Mutex
	closed        bool
	ports         []*port // port.go
	renewed       bool    // renew ran once
	conns         map[*served]bool
	wg            sync.WaitGroup // Serve loops
	connWG        sync.WaitGroup // connections
	drc           *drc
	trace         *tracer
	stop          chan struct{} // closed by Close
	nextConn      uint64
	objectSession bool // a successful lab handshake is never replaced
	// hook, set only by tests before Serve, runs at each hookPoint.
	hook func(hookPoint, *served)
}

// hookPoint is a place in the owner's loop just before it sets a deadline.
// A signal that lands there is overwritten by the owner's deadline, so
// only the end-reason check that follows the deadline catches it (NFS4
// review round 4, M4 and M13; pinned in hook_test.go).
type hookPoint int

const (
	beforeIdleDeadline hookPoint = iota
	beforeRecordDeadline
	beforeWriteDeadline
)

// at runs the test hook, if any, at p.
func (s *Server) at(p hookPoint, c *served) {
	if s.hook != nil {
		s.hook(p, c)
	}
}

// New validates c. It starts nothing; Serve starts the work.
func New(c Config) (*Server, error) {
	if !c.Enabled {
		return nil, errors.New("nfsfront: disabled (off by default)")
	}
	if (c.Service == nil) == (c.Relay == nil) || !c.Volume.Valid() || !c.Root.Valid() || c.Root.Home != c.Volume || c.IOBytes < 4096 || c.IOBytes > 1<<20 || len(c.Clients) == 0 {
		return nil, fmt.Errorf("nfsfront: %w: configuration", fsapi.Invalid)
	}
	if c.FinalRefusal == nil && !finalRefusalOptional() {
		return nil, fmt.Errorf("nfsfront: %w: no final refusal reporter (a blocked volume would answer JUKEBOX forever)", fsapi.Invalid)
	}
	if c.ObjectMode && (c.Authority == nil || c.FinalRefusal == nil || c.View != (View{}) || c.Claim != nil ||
		c.UnpinnedReads || c.References != 0 || c.IdleRelease != 0 || c.OpenHandles > 0 || c.Generation.Valid()) {
		return nil, fmt.Errorf("nfsfront: %w: object mode requires explicit authority and refusal, whole volume and no generation or reference settings", fsapi.Invalid)
	}
	if err := errors.Join(c.checkObjectObserver(), c.checkRelay()); err != nil {
		return nil, err
	}
	if c.MaxConnections == 0 {
		c.MaxConnections = 4
	}
	if c.MaxConnections < 1 || c.MaxConnections > 64 {
		return nil, fmt.Errorf("nfsfront: %w: connection limit", fsapi.Invalid)
	}
	if err := c.defaults(); err != nil {
		return nil, err
	}
	if err := c.checkClaim(); err != nil {
		return nil, err
	}
	if err := c.View.normalize(c.Volume, c.Root); err != nil {
		return nil, err
	}
	c.Clients = append([]netip.Addr(nil), c.Clients...)
	auth := c.Authority
	if auth == nil {
		auth = NewAuthority()
		if err := auth.Grant(1); err != nil {
			return nil, err
		}
	}
	s := &Server{c: c, auth: auth, slots: make(chan struct{}, c.MaxConnections), conns: make(map[*served]bool), drc: newDRC(c.DuplicateCacheEntries), trace: newTracer(c.Trace), stop: make(chan struct{}), refs: newRefTable(c.IdleRelease, c.References, time.Now)}
	s.refs.openLimit = c.OpenHandles
	if c.ObjectObserver != nil {
		s.drc = nil
	}
	// The write verifier changes with every server instance (RFC 1813 WRITE).
	if _, err := rand.Read(s.verifier[:]); err != nil {
		return nil, err
	}
	auth.mu.Lock()
	auth.servers = append(auth.servers, s)
	auth.mu.Unlock()
	return s, nil
}

// Serve accepts connections on l until Close. It returns nil after Close.
func (s *Server) Serve(l net.Listener) error {
	if s.c.ObjectMode && s.c.ObjectObserver == nil {
		_ = l.Close()
		return fmt.Errorf("nfsfront: %w: object mode needs acknowledged observations", fsapi.Unsupported)
	}
	s.mu.Lock()
	if s.closed {
		// Close ran first: this listener was never served, so close it here.
		s.mu.Unlock()
		_ = l.Close()
		return nil
	}
	if s.c.ObjectMode && len(s.ports) != 0 {
		s.mu.Unlock()
		_ = l.Close()
		return fmt.Errorf("nfsfront: %w: only one observed listener", fsapi.Invalid)
	}
	p := newPort(l)
	if s.renewed { // l can have collected connections from before RevokeAll
		if err := p.reopen(); err != nil {
			s.mu.Unlock()
			return err
		}
	}
	s.ports = append(s.ports, p)
	s.wg.Add(1)
	if !s.c.ObjectMode {
		s.idleOnce.Do(func() { s.wg.Add(1); go s.idleLoop() })
	}
	s.mu.Unlock()
	defer s.wg.Done()
	for {
		if l = s.listenerOf(p); l == nil {
			return nil // closed
		}
		conn, err := l.Accept()
		if err != nil && s.replaced(p, l) {
			continue
		}
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return nil
			}
			return err
		}
		if !s.admit(conn.RemoteAddr()) {
			s.counters.refused.Add(1)
			s.trace.log(TraceEvent{Event: "refused", Peer: peerString(conn.RemoteAddr()), Err: "not admitted"})
			(&served{conn: conn}).close(closeRefused)
			continue
		}
		select {
		case s.slots <- struct{}{}:
		default:
			s.counters.limited.Add(1)
			s.trace.log(TraceEvent{Event: "refused", Peer: peerString(conn.RemoteAddr()), Err: "connection limit"})
			(&served{conn: conn}).close(closeRefused)
			continue
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			(&served{conn: conn}).close(closeRefused)
			<-s.slots
			return nil
		}
		if p.l != l || s.objectSession {
			s.mu.Unlock()
			(&served{conn: conn}).close(closeRefused) // of before RevokeAll, unread
			<-s.slots
			continue
		}
		c := &served{conn: conn, gone: make(chan struct{})}
		if s.c.ObjectMode {
			c.objectContext, c.objectCancel = context.WithCancel(context.Background())
		}
		s.conns[c] = true
		s.connWG.Add(1)
		s.counters.accepted.Add(1)
		s.counters.open.Add(1)
		s.mu.Unlock()
		go s.serveConn(c)
	}
}

func (s *Server) admit(a net.Addr) bool {
	tcp, ok := a.(*net.TCPAddr)
	if !ok {
		return false
	}
	ap := tcp.AddrPort()
	if !s.c.AllowUnreservedPorts && ap.Port() >= 1024 {
		return false
	}
	addr := ap.Addr().Unmap()
	for _, c := range s.c.Clients {
		if c.Unmap() == addr {
			return true
		}
	}
	return false
}

// Close shuts down cleanly (task 655, NFS1-F1): every call in progress is
// answered, then each connection ends with a FIN (served.close, closeClean)
// while the authority holds, then the listeners close. Calls not yet read
// are not run; the client sends them again after it reconnects. An
// admitted fsapi request still completes inside the service. Close only
// signals the connections; each owner closes its own (conn.go). For
// ObjectObserver, Close interrupts the lab session and returns ErrNotClosed
// on an outstanding unconfirmed observation or unfinished drain.
func (s *Server) Close() error {
	if s.c.ObjectObserver != nil {
		return s.closeObserved()
	}
	s.mu.Lock()
	if !s.closed {
		close(s.stop)
	}
	s.closed = true
	// Wake connections waiting for a call; one in a call finishes it first.
	for c := range s.conns {
		c.signal(endShutdown)
	}
	s.mu.Unlock()
	s.connWG.Wait()
	// No call runs any more: drop every kept reference while the authority
	// still holds, so a clean restart leaves no active pin (task 265). A
	// revoked authority keeps them (fail closed).
	if _, ok := s.auth.admit(nil); ok {
		s.releaseAll(context.Background(), s.refs.drain())
		s.auth.done()
	}
	s.mu.Lock()
	var err error
	for _, p := range s.ports {
		if p.l != nil {
			err = errors.Join(err, p.l.Close())
		}
	}
	s.mu.Unlock()
	s.wg.Wait()
	return err
}

// errEnding ends a connection whose end was signalled (Revoke or Close).
var errEnding = errors.New("nfsfront: connection end signalled")

// errDropped ends a connection whose reply was dropped because its
// authority was revoked while the call ran (NFS4 Cache domain rule).
var errDropped = errors.New("nfsfront: reply dropped, authority revoked")

// serveConn answers calls in order. One connection never runs two calls at
// once, so a client's requests reach the service in the order sent. A
// connection that starts no call within IdleTimeout, or does not complete a
// call or take a reply within RecordTimeout, is closed. This goroutine is
// the connection's owner (conn.go).
func (s *Server) serveConn(c *served) {
	s.mu.Lock()
	s.nextConn++
	ct := connTrace{t: s.trace, id: s.nextConn, peer: peerString(c.conn.RemoteAddr())}
	s.mu.Unlock()
	ct.event(TraceEvent{Event: "open"})
	var why error
	defer func() { s.endConn(c, ct, why) }()
	if s.c.ObjectMode {
		defer c.objectCancel()
		why = s.serveObserved(c)
		return
	}
	var peer netip.Addr
	if tcp, ok := c.conn.RemoteAddr().(*net.TCPAddr); ok {
		peer = tcp.AddrPort().Addr()
	}
	r := bufio.NewReaderSize(c.conn, 64<<10)
	for why == nil {
		why = s.serveRecord(c, r, peer, ct)
	}
}

// serveRecord reads one record, answers it and writes the reply. A non-nil
// error ends the connection. Every deadline is set before the end reason is
// read, so a signal is never lost (served.signal).
func (s *Server) serveRecord(c *served, r *bufio.Reader, peer netip.Addr, ct connTrace) error {
	s.at(beforeIdleDeadline, c)
	_ = c.conn.SetReadDeadline(time.Now().Add(s.c.IdleTimeout))
	if ending, _ := c.ending(); ending {
		return errEnding
	}
	if _, err := r.Peek(1); err != nil {
		return err
	}
	s.at(beforeRecordDeadline, c)
	_ = c.conn.SetReadDeadline(time.Now().Add(s.c.RecordTimeout))
	if ending, _ := c.ending(); ending {
		return errEnding
	}
	msg, err := readRecord(r)
	if err != nil {
		return err
	}
	s.counters.calls.Add(1)
	start := time.Now()
	call := traceHeader(msg)
	call.Event = "call"
	ct.event(call)
	reply, epoch, held, cache := s.answer(context.Background(), c, peer, msg)
	if held {
		defer s.auth.done()
	}
	ct.reply(call, reply, cache, start)
	return s.reply(c, reply, epoch, held)
}

// reply writes one reply, fresh or cached. An admitted call's reply is
// written only while its epoch is still current; otherwise it is dropped
// and the connection ends with a reset. The write deadline is RecordTimeout.
func (s *Server) reply(c *served, reply []byte, epoch uint64, held bool) error {
	if held && !s.auth.current(epoch) {
		s.counters.dropped.Add(1)
		return errDropped
	}
	if reply == nil && held && s.c.Relay != nil {
		return errDropped // the serving node is not there yet: the client connects again
	}
	if reply == nil {
		return nil
	}
	s.at(beforeWriteDeadline, c)
	_ = c.conn.SetWriteDeadline(time.Now().Add(s.c.RecordTimeout))
	if _, reset := c.ending(); reset {
		s.counters.dropped.Add(1)
		return errDropped
	}
	return writeRecord(c.conn, reply)
}

// endConn closes a finished connection: cleanly while the server closes and
// the authority still holds, otherwise with a reset (Revoke, a dropped
// reply, an error, a deadline, a peer end). Only after the socket's Close
// has returned does the connection leave the registries; then it traces the
// close and frees its slot.
func (s *Server) endConn(c *served, ct connTrace, why error) {
	mode := closeReset
	if ending, reset := c.ending(); (ending || s.c.ObjectMode && errors.Is(why, io.EOF)) && !reset {
		if _, serving := s.auth.Serving(); serving {
			mode = closeClean
		}
	}
	c.close(mode)
	s.auth.unbind(c)
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
	close(c.gone)
	ev := TraceEvent{Event: "close"}
	if why != nil {
		ev.Err = why.Error()
	}
	ct.event(ev)
	s.counters.open.Add(^uint64(0))
	<-s.slots
	s.connWG.Done()
}

// answer returns the reply to one RPC message and, for an admitted call,
// the epoch it runs under (held; the caller calls auth.done). Admission
// comes first, so a call that is not admitted never reaches the duplicate
// request cache; the cache is keyed by the admitted epoch. cache is "hit"
// or "wait" when the reply came from the cache.
func (s *Server) answer(ctx context.Context, conn *served, peer netip.Addr, msg []byte) (reply []byte, epoch uint64, held bool, cache string) {
	c, deny, err := parseCall(msg)
	if deny != nil {
		return deny, 0, false, ""
	}
	if err != nil || c == nil {
		return nil, 0, false, ""
	}
	c.record = msg
	if c.prog == progNFS && c.vers == versNFS && gated(c) {
		var refusal uint32
		if epoch, refusal = s.admitCall(conn); refusal != nfs3OK {
			return refused(c, refusal), 0, false, ""
		}
		c.epoch, held = epoch, true
	}
	reply, cache = s.cached(ctx, peer, epoch, c)
	return reply, epoch, held, cache
}

// cached runs c through the duplicate request cache (drc.go) under epoch. A call without a
// peer is a relayed one, whose answer the relay keeps (Relayed).
func (s *Server) cached(ctx context.Context, peer netip.Addr, epoch uint64, c *call) ([]byte, string) {
	if s.drc == nil || !peer.IsValid() || c.prog != progNFS || c.vers != versNFS || !nonIdempotent[c.proc] || c.flavor != authSys {
		return s.dispatch(ctx, c), ""
	}
	e, dup := s.drc.begin(newDRCKey(peer, epoch, c, c.args.b))
	if dup {
		select {
		case <-e.done:
			return e.wait(s.stop), "hit"
		default:
			return e.wait(s.stop), "wait"
		}
	}
	reply := s.dispatch(ctx, c)
	s.drc.finish(e, reply)
	return reply, ""
}

// handle answers one RPC message from an unknown peer, without a
// connection, through admission and the duplicate request cache; nil means
// no reply. The fuzz tests use it.
func (s *Server) handle(msg []byte) []byte {
	reply, _, held, _ := s.answer(context.Background(), nil, netip.IPv6Unspecified(), msg)
	if held {
		s.auth.done()
	}
	return reply
}

func (s *Server) dispatch(ctx context.Context, c *call) []byte {
	switch c.prog {
	case progNFS:
		if c.vers != versNFS {
			return mismatch(c.xid, versNFS)
		}
		return s.checked(ctx, c)
	case progMount:
		if c.vers != versMount {
			return mismatch(c.xid, versMount)
		}
		if s.c.ObjectMode && c.proc != mountNull && c.proc != mountMnt {
			return accepted(c.xid, acceptProcUnavail).b
		}
		return s.mount(c)
	default:
		return accepted(c.xid, acceptProgUnavail).b
	}
}

func mismatch(xid, vers uint32) []byte {
	e := accepted(xid, acceptProgMismatch)
	e.uint32(vers)
	e.uint32(vers)
	return e.b
}
