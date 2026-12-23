package nfsfront

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
)

// port is one address that Serve accepts on. Its listener is replaced by renew; the
// server's mu guards the fields. A connection counts only if its listener is still
// the port's when it is registered: one that Accept handed over late, or that waited
// in the queue of a replaced listener, is closed unread.
type port struct {
	l    net.Listener  // nil while it could not be reopened
	addr net.Addr      // of the first listener
	open chan struct{} // closed once l is set again
}

func newPort(l net.Listener) *port { return &port{l: l, addr: l.Addr()} }

// reopen replaces the listener. After an error there is none. The caller holds mu.
func (p *port) reopen() error {
	if p.l != nil {
		_ = p.l.Close() // Listen fails if it is still open
		p.l, p.open = nil, make(chan struct{})
	}
	l, err := net.Listen(p.addr.Network(), p.addr.String())
	if err != nil {
		return fmt.Errorf("nfsfront: reopen the listener: %w", err)
	}
	p.l = l
	close(p.open)
	return nil
}

// listenerOf returns the port's listener now, and waits for one if there is none. nil
// means that the server closed.
func (s *Server) listenerOf(p *port) net.Listener {
	for {
		s.mu.Lock()
		l, open := p.l, p.open
		s.mu.Unlock()
		if l != nil {
			return l
		}
		select {
		case <-open:
		case <-s.stop:
			return nil
		}
	}
}

// replaced reports that l is not the port's listener any more.
func (s *Server) replaced(p *port, l net.Listener) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return p.l != l
}

func (s *Server) listenerLost() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.ports, func(p *port) bool { return p.l == nil })
}

// renew ends every accepted connection with a reset and replaces every listener. The
// replacement and the list of connections are one step, so each connection is either
// on that list or comes through a new listener. It returns nil once all have ended
// and every port listens again. A server that closes opens nothing.
func (s *Server) renew(ctx context.Context) error {
	s.mu.Lock()
	var err error
	for _, p := range s.ports {
		if s.closed {
			break
		}
		err = errors.Join(err, p.reopen())
	}
	s.renewed = true
	conns := make([]*served, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		c.signal(endReset)
	}
	for _, c := range conns {
		select {
		case <-c.gone:
		case <-ctx.Done():
			return errors.Join(err, ErrNotClosed)
		}
	}
	return err
}
