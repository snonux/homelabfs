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
	// Volume and Root identify the exported volume and its root directory.
	Volume fsapi.UUID
	Root   fsapi.ObjectID
	// IOBytes is the largest READ or WRITE payload the service admits.
	IOBytes int
	// Clients lists the only source addresses admitted. It must not be empty.
	Clients []netip.Addr
	// AllowUnreservedPorts admits client source ports of 1024 and above. It
	// is for in-process tests only; kernel clients use reserved ports.
	AllowUnreservedPorts bool
	// MaxConnections bounds concurrent client connections (default 4).
	MaxConnections int
	// IdleTimeout closes a connection that starts no call for this long
	// (default DefaultIdleTimeout). A kernel client reconnects on its own.
	IdleTimeout time.Duration
	// RecordTimeout bounds receiving one call once it has started, and
	// sending one reply (default DefaultRecordTimeout). Together with
	// IdleTimeout, stalled admitted connections cannot hold every slot.
	RecordTimeout time.Duration
	// DuplicateCacheEntries bounds the duplicate request cache (drc.go);
	// zero means DefaultDuplicateCacheEntries.
	DuplicateCacheEntries int
	// Trace, if set, receives one JSON line per connection, call and reply
	// (trace.go). For debugging only; nil logs nothing.
	Trace io.Writer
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
	verifier [8]byte
	slots    chan struct{}
	cookies  cookieTable   // READDIR cookies (NFS2, readdir.go)
	leaked   atomic.Uint64 // references settle could not drop (namespace.go)

	mu       sync.Mutex
	closed   bool
	listener []net.Listener
	conns    map[net.Conn]bool
	wg       sync.WaitGroup // Serve loops
	connWG   sync.WaitGroup // connections
	drc      *drc
	trace    *tracer
	stop     chan struct{} // closed by Close
	nextConn uint64
}

// New validates c. It starts nothing; Serve starts the work.
func New(c Config) (*Server, error) {
	if !c.Enabled {
		return nil, errors.New("nfsfront: disabled (off by default)")
	}
	if c.Service == nil || !c.Volume.Valid() || !c.Root.Valid() || c.Root.Home != c.Volume || c.IOBytes < 4096 || c.IOBytes > 1<<20 || len(c.Clients) == 0 {
		return nil, fmt.Errorf("nfsfront: %w: configuration", fsapi.Invalid)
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
	c.Clients = append([]netip.Addr(nil), c.Clients...)
	s := &Server{c: c, slots: make(chan struct{}, c.MaxConnections), conns: make(map[net.Conn]bool), drc: newDRC(c.DuplicateCacheEntries), trace: newTracer(c.Trace), stop: make(chan struct{})}
	// The write verifier changes with every server instance (RFC 1813 WRITE).
	if _, err := rand.Read(s.verifier[:]); err != nil {
		return nil, err
	}
	return s, nil
}

// Serve accepts connections on l until Close. It returns nil after Close.
func (s *Server) Serve(l net.Listener) error {
	s.mu.Lock()
	if s.closed {
		// Close ran first: this listener was never served, so close it here.
		s.mu.Unlock()
		_ = l.Close()
		return nil
	}
	s.listener = append(s.listener, l)
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()
	for {
		conn, err := l.Accept()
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
			s.trace.log(TraceEvent{Event: "refused", Peer: peerString(conn.RemoteAddr()), Err: "not admitted"})
			_ = conn.Close()
			continue
		}
		select {
		case s.slots <- struct{}{}:
		default:
			s.trace.log(TraceEvent{Event: "refused", Peer: peerString(conn.RemoteAddr()), Err: "connection limit"})
			_ = conn.Close()
			continue
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			<-s.slots
			return nil
		}
		s.conns[conn] = true
		s.connWG.Add(1)
		s.mu.Unlock()
		go s.serveConn(conn)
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

// closeLinger bounds how long a closing connection waits for the client's
// own FIN after the server's.
const closeLinger = 2 * time.Second

// Close shuts down cleanly (task 655, NFS1-F1): every call in progress is
// answered, then each connection ends with a normal FIN (closeGracefully),
// then the listeners close. Calls not yet read are not run; the client
// sends them again after it reconnects. An admitted fsapi request still
// completes inside the service.
func (s *Server) Close() error {
	s.mu.Lock()
	if !s.closed {
		close(s.stop)
	}
	s.closed = true
	// Wake connections waiting for a call; one in a call finishes it first.
	for c := range s.conns {
		_ = c.SetReadDeadline(time.Now())
	}
	s.mu.Unlock()
	s.connWG.Wait()
	s.mu.Lock()
	var err error
	for _, l := range s.listener {
		err = errors.Join(err, l.Close())
	}
	s.mu.Unlock()
	s.wg.Wait()
	return err
}

func (s *Server) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// closeGracefully sends FIN, discards what the client still sends until its
// own FIN (or closeLinger), then closes. Closing with unread data would send
// a reset instead.
func closeGracefully(conn net.Conn) {
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.CloseWrite()
		_ = conn.SetReadDeadline(time.Now().Add(closeLinger))
		_, _ = io.Copy(io.Discard, conn)
	}
	_ = conn.Close()
}

// serveConn answers calls in order. One connection never runs two calls at
// once, so a client's requests reach the service in the order sent. A
// connection that starts no call within IdleTimeout, or does not complete a
// call or take a reply within RecordTimeout, is closed.
func (s *Server) serveConn(conn net.Conn) {
	s.mu.Lock()
	s.nextConn++
	ct := connTrace{t: s.trace, id: s.nextConn, peer: peerString(conn.RemoteAddr())}
	s.mu.Unlock()
	ct.event(TraceEvent{Event: "open"})
	var why error
	defer func() { s.endConn(conn, ct, why) }()
	var peer netip.Addr
	if tcp, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		peer = tcp.AddrPort().Addr()
	}
	r := bufio.NewReaderSize(conn, 64<<10)
	for why == nil {
		why = s.serveRecord(conn, r, peer, ct)
	}
}

// serveRecord reads one record, answers it and writes the reply. A non-nil
// error ends the connection.
func (s *Server) serveRecord(conn net.Conn, r *bufio.Reader, peer netip.Addr, ct connTrace) error {
	_ = conn.SetReadDeadline(time.Now().Add(s.c.IdleTimeout))
	// After the deadline is set: Close either is seen here or resets the
	// deadline to now after this point.
	if s.isClosed() {
		return net.ErrClosed
	}
	if _, err := r.Peek(1); err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(s.c.RecordTimeout))
	msg, err := readRecord(r)
	if err != nil {
		return err
	}
	start := time.Now()
	call := traceHeader(msg)
	call.Event = "call"
	ct.event(call)
	reply, cache := s.answer(peer, msg)
	ct.reply(call, reply, cache, start)
	if reply == nil {
		return nil
	}
	_ = conn.SetWriteDeadline(time.Now().Add(s.c.RecordTimeout))
	return writeRecord(conn, reply)
}

// endConn closes a finished connection (gracefully while the server
// closes), traces the close and frees its slot.
func (s *Server) endConn(conn net.Conn, ct connTrace, why error) {
	s.mu.Lock()
	delete(s.conns, conn)
	closing := s.closed
	s.mu.Unlock()
	if closing {
		closeGracefully(conn)
	} else {
		_ = conn.Close()
	}
	ev := TraceEvent{Event: "close"}
	if why != nil {
		ev.Err = why.Error()
	}
	ct.event(ev)
	<-s.slots
	s.connWG.Done()
}

// answer returns the reply to one RPC message, and "hit" or "wait" when it
// came from the duplicate request cache.
func (s *Server) answer(peer netip.Addr, msg []byte) ([]byte, string) {
	c, deny, err := parseCall(msg)
	if deny != nil {
		return deny, ""
	}
	if err != nil || c == nil {
		return nil, ""
	}
	if s.drc == nil || c.prog != progNFS || c.vers != versNFS || !nonIdempotent[c.proc] || c.flavor != authSys {
		return s.dispatch(c), ""
	}
	e, dup := s.drc.begin(newDRCKey(peer, s.servingEpoch(), c, c.args.b))
	if dup {
		select {
		case <-e.done:
			return e.wait(s.stop), "hit"
		default:
			return e.wait(s.stop), "wait"
		}
	}
	reply := s.dispatch(c)
	s.drc.finish(e, reply)
	return reply, ""
}

// handle answers one RPC message from an unknown peer, through the
// duplicate request cache; nil means no reply. The fuzz tests use it.
func (s *Server) handle(msg []byte) []byte {
	reply, _ := s.answer(netip.Addr{}, msg)
	return reply
}

func (s *Server) dispatch(c *call) []byte {
	switch c.prog {
	case progNFS:
		if c.vers != versNFS {
			return mismatch(c.xid, versNFS)
		}
		return s.nfs(context.Background(), c)
	case progMount:
		if c.vers != versMount {
			return mismatch(c.xid, versMount)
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
