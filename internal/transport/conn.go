package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

type writeRequest struct {
	data   []byte
	result chan error
}

// Conn is one authenticated class within a control-owned session. Send has one
// framing writer; Receive serializes readers. A successful Send means socket
// delivery only, never receipt, durability, acceptance or serving readiness.
type Conn struct {
	endpoint         *Endpoint
	raw              net.Conn
	limits           Limits
	timeout          time.Duration
	queue            chan writeRequest
	done, writerDone chan struct{}
	idle             chan []byte // the PING that writeLoop repeats, once (keepalive.go)
	incoming         chan Frame
	once             sync.Once

	budgetMu                           sync.Mutex
	queuedBytes                        uint64
	queuedOps                          uint32
	peer, peerInc, session, connection fsapi.UUID
	class                              Class

	// normal is the negotiated runtime capability of a normal 3.0 session
	// (nil: protocol 1.0). offer is a normal acceptor's own capability,
	// used only to read the first frame.
	normal atomic.Pointer[NormalCapability]
	offer  *NormalCapability

	// Of takeover sessions (takeover.go). place is guarded by the Endpoint's lock until the
	// handshake is over; dialled never changes; lastRead is when the last frame came.
	place         connPlace
	dialled       bool
	offerTakeover bool
	unready       bool // accepted without an offer by an endpoint that is Normal: errUnready
	lastRead      atomic.Pointer[time.Time]
}

// Info is an immutable authenticated connection description.
type Info struct {
	Peer, Incarnation, Session, Connection fsapi.UUID
	Class                                  Class
	Limits                                 Limits
}

// IdleLimit is Config.Timeout: a connection that reads no whole frame for so long ends,
// and so does one whose peer takes so long to take a frame. A protocol on it that lets
// one side work for longer must send something meanwhile.
func (c *Conn) IdleLimit() time.Duration { return c.timeout }

func newConn(e *Endpoint, raw net.Conn, limits Limits, timeout time.Duration) *Conn {
	return &Conn{endpoint: e, raw: raw, limits: limits, timeout: timeout, queue: make(chan writeRequest, limits.Queue), done: make(chan struct{}), writerDone: make(chan struct{}), incoming: make(chan Frame), idle: make(chan []byte, 1)}
}

// Info returns negotiated identities; call only after Dial or Accept succeeds.
func (c *Conn) Info() Info {
	return Info{c.peer, c.peerInc, c.session, c.connection, c.class, c.limits}
}

// Send queues an owned copy with bounded bytes/operations. Capacity failure is
// immediate backpressure. Cancellation after queuing closes this socket because
// delivery may be partial; the operation's protocol outcome remains uncertain.
func (c *Conn) Send(ctx context.Context, kind Kind, binding, correlation fsapi.UUID, body []byte) error {
	id := c.endpoint.cfg.Identity
	f := Frame{Kind: kind, Class: c.class, Session: c.session, Connection: c.connection, Source: id.Node, SourceIncarnation: id.Incarnation, Destination: c.peer, DestinationIncarnation: c.peerInc, Correlation: correlation, Binding: binding, Body: body}
	if !allowedClass(kind, c.class) {
		return fmt.Errorf("message disallowed on connection class")
	}
	if err := c.endpoint.authorize(c, f, Outgoing); err != nil {
		return err
	}
	return c.sendFrame(ctx, f)
}

// Receive reads one complete envelope, checks current identity/session and asks
// the protocol Authorizer before dispatch. The returned body is owned by caller.
func (c *Conn) Receive(ctx context.Context) (Frame, error) {
	select {
	case <-ctx.Done():
		return Frame{}, ctx.Err()
	case <-c.done:
		return Frame{}, net.ErrClosed
	case f := <-c.incoming:
		if err := c.endpoint.authorize(c, f, Incoming); err != nil {
			return Frame{}, err
		}
		return f, nil
	}
}

// Close invalidates this socket and drains its writer. Closing a control socket
// also invalidates all classes of its session. Replication retention is separate.
func (c *Conn) Close() error {
	c.stop()
	<-c.writerDone
	return nil
}

func (c *Conn) stopped() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}
func (c *Conn) stop() { c.once.Do(func() { close(c.done); _ = c.raw.Close() }) }
func (c *Conn) reserve(n uint64) bool {
	c.budgetMu.Lock()
	defer c.budgetMu.Unlock()
	if c.queuedOps >= c.limits.Operations || c.queuedOps >= c.limits.Queue || n > c.limits.Bytes-c.queuedBytes {
		return false
	}
	c.queuedOps++
	c.queuedBytes += n
	return true
}
func (c *Conn) release(n uint64) {
	c.budgetMu.Lock()
	c.queuedOps--
	c.queuedBytes -= n
	c.budgetMu.Unlock()
}
func (c *Conn) sendFrame(ctx context.Context, f Frame) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.check(f); err != nil {
		return err
	}
	size := uint64(HeaderSize) + uint64(len(f.Body))
	if !c.reserve(size) {
		return fmt.Errorf("transport queue capacity")
	}
	b, err := c.encode(f)
	if err != nil {
		c.release(size)
		return err
	}
	req := writeRequest{b, make(chan error, 1)}
	c.budgetMu.Lock()
	if c.stopped() {
		c.queuedOps--
		c.queuedBytes -= size
		c.budgetMu.Unlock()
		return net.ErrClosed
	}
	select {
	case c.queue <- req:
		c.budgetMu.Unlock()
	default:
		c.queuedOps--
		c.queuedBytes -= size
		c.budgetMu.Unlock()
		return fmt.Errorf("transport queue capacity")
	}

	// Wait for the writer's own verdict, not c.done: a peer that closes the
	// session in reaction to this very frame would otherwise turn a written
	// frame into net.ErrClosed. Every queued request gets a result: the
	// writer answers the one it takes, and drainQueue (after stop, under
	// budgetMu) answers the rest. Writes are bounded by the write deadline.
	select {
	case <-ctx.Done():
		c.stop()
		return ctx.Err()
	case err := <-req.result:
		return err
	}
}
func (c *Conn) writeLoop() {
	defer c.endpoint.workers.Done()
	defer close(c.writerDone)
	defer c.endpoint.detach(c)
	defer c.drainQueue()
	defer c.stop()
	var ping keepalive
	defer func() { ping.stop() }()
	for {
		select {
		case <-c.done:
			return
		case wire := <-c.idle:
			ping.start(c, wire)
		case <-ping.due():
			if c.writeWire(ping.wire) != nil {
				return
			}
			ping.start(c, ping.wire)
		case req := <-c.queue:
			if c.stopped() {
				c.release(uint64(len(req.data)))
				req.result <- net.ErrClosed
				return
			}
			err := c.writeWire(req.data)
			c.release(uint64(len(req.data)))
			req.result <- err
			if err != nil {
				return
			}
			if ping.wire != nil {
				ping.start(c, ping.wire)
			}
		}
	}
}

func (c *Conn) writeWire(b []byte) error {
	if err := c.raw.SetWriteDeadline(c.endpoint.cfg.Clock.Now().Add(c.timeout)); err != nil {
		return err
	}
	return writeAll(c.raw, b)
}

func (c *Conn) readFrame(ctx context.Context, limit uint32) (Frame, error) {
	return c.receive(ctx, limit, nil)
}

func (c *Conn) readGreeting(ctx context.Context, limit uint32, local Frame) (Frame, error) {
	return c.receive(ctx, limit, &local)
}

func (c *Conn) receive(ctx context.Context, limit uint32, local *Frame) (Frame, error) {
	if err := ctx.Err(); err != nil {
		return Frame{}, err
	}
	deadline := c.endpoint.cfg.Clock.Now().Add(c.timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := c.raw.SetReadDeadline(deadline); err != nil {
		return Frame{}, err
	}
	finished := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = c.raw.SetReadDeadline(c.endpoint.cfg.Clock.Now()); close(finished) })
	defer func() {
		if !stop() {
			<-finished
		}
	}()
	b, err := readRaw(c.raw, limit)
	if ctx.Err() != nil {
		return Frame{}, ctx.Err()
	}
	if err != nil {
		return Frame{}, err
	}
	if c.place == placeTakeover && c.dialled { // for the age that checkStep asks for
		now := c.endpoint.cfg.Clock.Now()
		c.lastRead.Store(&now)
	}
	if local != nil && c.endpoint.cfg.VersionGate {
		if err := c.checkVersion(b, *local); errors.Is(err, net.ErrClosed) {
			return Frame{}, err // this node's own end
		} else if err != nil {
			return Frame{}, &frameError{err}
		}
	}
	f, err := c.decode(b, limit)
	if err != nil {
		return Frame{}, &frameError{err}
	}
	return f, nil
}
func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		if n <= 0 || n > len(b) {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}
func allowedClass(k Kind, c Class) bool {
	switch k {
	case Data:
		return c == Live || c == Bulk
	case ArtifactChunk:
		return c == Bulk
	case Error, Close, Ping, Pong:
		return true
	case NormalControl:
		return c == Control || c == Live || c == Bulk // the control kind fixes which
	default:
		return c == Control
	}
}

func (c *Conn) readLoop() {
	defer c.endpoint.workers.Done()
	defer c.stop()
	if c.startKeepalive() != nil {
		return
	}
	for {
		f, err := c.readFrame(context.Background(), c.limits.Message)
		if err != nil {
			if _, bad := errors.AsType[*frameError](err); bad {
				c.endpoint.tellsOfTakeover(c, 0)
			}
			return
		}
		id := c.endpoint.cfg.Identity
		if f.Session != c.session || f.Connection != c.connection || f.Source != c.peer || f.SourceIncarnation != c.peerInc || f.Destination != id.Node || f.DestinationIncarnation != id.Incarnation || f.Class != c.class || !allowedClass(f.Kind, c.class) {
			c.endpoint.tellsOfTakeover(c, f.Kind)
			return
		}
		if f.Kind == Ping && c.normal.Load().keepalives() {
			if !c.endpoint.current(c) {
				return
			}
			continue
		}
		if err := c.endpoint.authorize(c, f, Incoming); err != nil {
			return
		}
		deliveryDeadline := c.endpoint.cfg.Clock.NewTimer(c.timeout)
		select {
		case c.incoming <- f:
			deliveryDeadline.Stop()
		case <-c.done:
			deliveryDeadline.Stop()
			return
		case <-deliveryDeadline.C():
			return
		}
	}
}

func (c *Conn) drainQueue() {
	c.budgetMu.Lock()
	defer c.budgetMu.Unlock()
	for {
		select {
		case req := <-c.queue:
			c.queuedOps--
			c.queuedBytes -= uint64(len(req.data))
			req.result <- net.ErrClosed
		default:
			return
		}
	}
}
