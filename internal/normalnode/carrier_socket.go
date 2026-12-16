package normalnode

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// SocketLink is the carrier Link over one live normal 3.0 socket session
// (task 135, R11; Replication-protocol.md, "Daemon wiring (R11)"): the
// session's control connection and, when one was dialled, its live
// connection, both from a transport.Endpoint with Config.Normal set. Send
// writes the carrier's exact envelope (transport.Conn.SendNormal, which
// checks it with the Endpoint's Authorizer again); a socket delivers in send
// order per connection, as Link requires. Bulk is not carried (historical
// forwarding is not wired).
type SocketLink struct {
	control, live *transport.Conn
}

// NewSocketLink checks that control is a normal control connection and live,
// if set, a normal live connection of the same session and peer.
func NewSocketLink(control, live *transport.Conn) (*SocketLink, error) {
	if control == nil || control.Info().Class != transport.Control || control.NormalDescriptor() == nil {
		return nil, fmt.Errorf("normalnode: socket link needs a normal control connection")
	}
	if live != nil {
		c, l := control.Info(), live.Info()
		if l.Class != transport.Live || l.Session != c.Session || l.Peer != c.Peer || l.Incarnation != c.Incarnation || live.NormalDescriptor() == nil {
			return nil, fmt.Errorf("normalnode: live connection of another session or protocol")
		}
	}
	return &SocketLink{control: control, live: live}, nil
}

func (l *SocketLink) conn(class transport.Class) (*transport.Conn, error) {
	switch {
	case class == transport.Control:
		return l.control, nil
	case class == transport.Live && l.live != nil:
		return l.live, nil
	}
	return nil, fmt.Errorf("%w: no %v connection on the session", ErrNotReady, class)
}

// Connection is the authenticated connection ID of class.
func (l *SocketLink) Connection(class transport.Class) (fsapi.UUID, error) {
	c, err := l.conn(class)
	if err != nil {
		return fsapi.UUID{}, err
	}
	return c.Info().Connection, nil
}

// Send writes one exact normal 3.0 envelope on class's connection.
func (l *SocketLink) Send(ctx context.Context, class transport.Class, wire []byte) error {
	c, err := l.conn(class)
	if err != nil {
		return err
	}
	return c.SendNormal(ctx, wire)
}

// Close closes the session's sockets (closing control ends the session).
func (l *SocketLink) Close() error {
	err := l.control.Close()
	if l.live != nil {
		err = errors.Join(err, l.live.Close())
	}
	return err
}

func (l *SocketLink) conns() []*transport.Conn {
	if l.live == nil {
		return []*transport.Conn{l.control}
	}
	return []*transport.Conn{l.control, l.live}
}

// OpenSocket opens a carrier session over a live normal socket session of
// cluster clusterID. Open binds it with the HFSNCAP descriptor the greeting
// negotiated and sends the local manifest; only then does one reader per
// connection start delivering (the hold-until-Open contract: the transport
// holds what arrives earlier, within its handoff timeout). A connection
// that ends, or an envelope Deliver refuses, closes the session and its
// sockets; a session Replication closes closes its sockets (forget).
func (s *SessionCarrier) OpenSocket(ctx context.Context, clusterID fsapi.UUID, link *SocketLink) error {
	if link == nil {
		return fmt.Errorf("normalnode: session without a link")
	}
	info := link.control.Info()
	peer := cluster.Identity{Cluster: clusterID, Node: info.Peer, Incarnation: info.Incarnation}
	if err := s.Open(ctx, peer, info.Session, link.control.NormalDescriptor(), link); err != nil {
		_ = link.Close()
		return err
	}
	for _, c := range link.conns() {
		s.startReader(info.Session, c, link)
	}
	return nil
}

// startReader delivers what c receives until it ends or the carrier closes,
// then closes the session and its sockets.
func (s *SessionCarrier) startReader(id fsapi.UUID, c *transport.Conn, link *SocketLink) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.repl.CloseSession(id)
		_ = link.Close()
		return
	}
	s.readers.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.readers.Done()
		// readSocket only returns on an error; one after the carrier's
		// own close (readCtx done) is the shutdown, not a refusal.
		if err := s.readSocket(c); s.readCtx.Err() == nil {
			s.record(fmt.Errorf("normalnode: socket session ended: %w", err))
		}
		s.repl.CloseSession(id)
		_ = link.Close()
	}()
}

// readSocket hands every envelope c receives to Deliver, unchanged.
func (s *SessionCarrier) readSocket(c *transport.Conn) error {
	class := c.Info().Class
	for {
		f, err := c.Receive(s.readCtx)
		if err != nil {
			return err
		}
		wire, err := transport.EncodeNormalFrame(f, transport.MaxMessage, runtimeCapability)
		if err == nil {
			err = s.Deliver(class, wire)
		}
		if err != nil {
			return err
		}
	}
}

// record keeps err as the carrier's last refusal.
func (s *SessionCarrier) record(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastErr = err
}
