package nfsfront

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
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
	// Authority gates every call that reads or changes the volume (NFS4).
	// Nil keeps the NFS1 single-node behaviour: the server serves under its
	// own fixed authority. The daemon wiring (NFS5) passes its own.
	Authority *Authority
}

// Server answers NFSv3 and MOUNT v3 over TCP for one volume. It keeps no
// filesystem state of its own: file handles carry stable object identities.
type Server struct {
	c    Config
	auth *Authority
	// writeTimeout is the write deadline of one reply (replyWriteTimeout).
	writeTimeout time.Duration
	verifier     [8]byte
	slots        chan struct{}
	cookies      cookieTable   // READDIR cookies (NFS2, readdir.go)
	leaked       atomic.Uint64 // references settle could not drop (namespace.go)

	mu       sync.Mutex
	closed   bool
	listener []net.Listener
	conns    map[net.Conn]bool
	wg       sync.WaitGroup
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
	c.Clients = append([]netip.Addr(nil), c.Clients...)
	auth := c.Authority
	if auth == nil {
		auth = NewAuthority()
		if err := auth.Grant(1); err != nil {
			return nil, err
		}
	}
	s := &Server{c: c, auth: auth, writeTimeout: replyWriteTimeout, slots: make(chan struct{}, c.MaxConnections), conns: make(map[net.Conn]bool)}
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
		// Refused connections never carried a reply, so a normal close
		// leaks nothing; every served connection ends with resetConn.
		if !s.admit(conn.RemoteAddr()) {
			_ = conn.Close()
			continue
		}
		select {
		case s.slots <- struct{}{}:
		default:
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
		s.wg.Add(1)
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

// Close stops accepting, closes every connection and waits for in-flight
// calls. An admitted fsapi request still completes inside the service.
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	var err error
	for _, l := range s.listener {
		err = errors.Join(err, l.Close())
	}
	for c := range s.conns {
		resetConn(c)
	}
	s.mu.Unlock()
	s.wg.Wait()
	return err
}

// serveConn answers calls in order. One connection never runs two calls at
// once, so a client's requests reach the service in the order sent.
func (s *Server) serveConn(conn net.Conn) {
	detach := s.auth.attach(func() { resetConn(conn) })
	defer func() {
		// Every close is a reset (NFS4 review round 2): a graceful close
		// would let the kernel keep sending buffered reply bytes after a
		// later Revoke reported closed. The reset runs before detach, so
		// the connection stays attached until its socket is gone.
		resetConn(conn)
		detach()
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
		<-s.slots
		s.wg.Done()
	}()
	r := bufio.NewReaderSize(conn, 64<<10)
	for {
		msg, err := readRecord(r)
		if err != nil {
			return
		}
		if !s.answer(conn, msg) {
			return
		}
	}
}

// answer handles one message and writes its reply. It reports false when
// the connection must close: a write failed, or the call's authority was
// revoked while it ran, so its reply is dropped (NFS4 Cache domain rule).
func (s *Server) answer(conn net.Conn, msg []byte) bool {
	reply, epoch, held := s.handle(msg)
	if held {
		defer s.auth.done()
		if !s.auth.current(epoch) {
			return false
		}
	}
	if reply == nil {
		return true
	}
	// A stalled reader cannot hold this goroutine past the deadline.
	_ = conn.SetWriteDeadline(time.Now().Add(s.writeTimeout))
	return writeRecord(conn, reply) == nil
}

// resetConn closes conn with linger 0: unsent bytes are discarded and the
// peer gets a reset, so nothing more of it goes on the wire. Every
// server-side close of an NFS connection uses it. Go's Close returns only
// after close(2) ran (a blocked Write drops its reference first), so once
// it returns no byte of this socket can leave.
func resetConn(conn net.Conn) {
	if l, ok := conn.(interface{ SetLinger(int) error }); ok {
		_ = l.SetLinger(0)
	}
	_ = conn.Close()
}

// handle answers one RPC message; nil means no reply. held reports a call
// admitted by the authority under epoch.
func (s *Server) handle(msg []byte) (reply []byte, epoch uint64, held bool) {
	c, deny, err := parseCall(msg)
	if deny != nil {
		return deny, 0, false
	}
	if err != nil || c == nil {
		return nil, 0, false
	}
	switch c.prog {
	case progNFS:
		if c.vers != versNFS {
			return mismatch(c.xid, versNFS), 0, false
		}
		return s.admitted(context.Background(), c)
	case progMount:
		if c.vers != versMount {
			return mismatch(c.xid, versMount), 0, false
		}
		return s.mount(c), 0, false
	default:
		return accepted(c.xid, acceptProgUnavail).b, 0, false
	}
}

func mismatch(xid, vers uint32) []byte {
	e := accepted(xid, acceptProgMismatch)
	e.uint32(vers)
	e.uint32(vers)
	return e.b
}
