package daemoncli

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/transport"
)

// maxPendingPeers bounds the accepted half-sessions waiting for their other
// connection.
const maxPendingPeers = 16

// pendingSession is one peer's accepted control and live connections of a
// session not yet opened.
type pendingSession struct{ control, live *transport.Conn }

func (p pendingSession) close() {
	for _, c := range []*transport.Conn{p.control, p.live} {
		if c != nil {
			_ = c.Close()
		}
	}
}

// acceptLoop pairs each accepted control connection with the live
// connection of the same session and opens it on the carrier
// (OpenSocket). A newer connection of a peer replaces that peer's pending
// half-session; bulk connections are not carried and are closed.
func (s *replicationServe) acceptLoop(ctx context.Context) {
	pending := map[fsapi.UUID]pendingSession{}
	defer func() {
		for _, p := range pending {
			p.close()
		}
	}()
	for {
		c, err := s.node.Transport().Accept(ctx)
		if err != nil {
			return // canceled or the endpoint closed
		}
		peer := c.Info().Peer
		p, ok := s.pair(pending[peer], c)
		delete(pending, peer)
		switch {
		case ok:
			s.open(ctx, p)
		case p.control != nil || p.live != nil:
			if len(pending) >= maxPendingPeers {
				p.close()
				continue
			}
			pending[peer] = p
		}
	}
}

// pair adds c to p. It reports a complete session; a connection of another
// session or class replaces what p held, which is closed.
func (s *replicationServe) pair(p pendingSession, c *transport.Conn) (pendingSession, bool) {
	other := p.control
	if other == nil {
		other = p.live
	}
	if other != nil && other.Info().Session != c.Info().Session {
		p.close()
		p = pendingSession{}
	}
	switch c.Info().Class {
	case transport.Control:
		if p.control != nil {
			_ = p.control.Close()
		}
		p.control = c
	case transport.Live:
		if p.live != nil {
			_ = p.live.Close()
		}
		p.live = c
	default:
		_ = c.Close()
	}
	return p, p.control != nil && p.live != nil
}

// open opens one session's sockets on the carrier. OpenSocket closes them
// itself when it refuses.
func (s *replicationServe) open(ctx context.Context, p pendingSession) {
	link, err := normalnode.NewSocketLink(p.control, p.live)
	if err != nil {
		p.close()
		s.report("accepted session", err)
		return
	}
	s.report("accepted session", s.node.Carrier().OpenSocket(ctx, s.node.Cluster(), link))
}

// dialLoop installs the authority once it is present, dials every
// dependency the node has no session with (so a session that closed, for
// example an idle one at the transport's read timeout, is redialled) and
// reports READY changes, once per tick until ctx is canceled.
func (s *replicationServe) dialLoop(ctx context.Context) {
	t := time.NewTicker(s.opts.tick)
	defer t.Stop()
	for {
		s.step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *replicationServe) step(ctx context.Context) {
	installed, err := s.node.InstallAuthority()
	if !installed || err != nil {
		s.report("authority", err)
		return
	}
	r := s.node.Replication()
	for _, peer := range r.DialPeers() {
		if _, ok := r.SessionWith(peer.Node); !ok {
			s.report("dial", s.dial(ctx, peer.Node))
		}
	}
	if ready := r.Ready() == nil; ready != s.ready {
		s.ready = ready
		s.log.Info("replication READY changed", "ready", ready)
	}
}

// dial opens a control and a live connection to peer's first registry
// address and opens the session on the carrier.
func (s *replicationServe) dial(ctx context.Context, peer fsapi.UUID) error {
	n, ok := s.registry.Node(peer)
	if !ok || len(n.Addresses) == 0 {
		return fmt.Errorf("peer %s has no registry address", peer)
	}
	addr := netip.AddrPortFrom(n.Addresses[0], s.port)
	ctx, cancel := context.WithTimeout(ctx, s.opts.timeout)
	defer cancel()
	e := s.node.Transport()
	control, err := e.Dial(ctx, peer, addr, transport.Control)
	if err != nil {
		return err
	}
	live, err := e.Dial(ctx, peer, addr, transport.Live)
	if err != nil {
		_ = control.Close()
		return err
	}
	link, err := normalnode.NewSocketLink(control, live)
	if err != nil {
		_, _ = control.Close(), live.Close()
		return err
	}
	return s.node.Carrier().OpenSocket(ctx, s.node.Cluster(), link)
}

// report logs err when it differs from the last one reported.
func (s *replicationServe) report(what string, err error) {
	if err == nil {
		return
	}
	msg := what + ": " + err.Error()
	s.mu.Lock()
	repeated := msg == s.lastErr
	s.lastErr = msg
	s.mu.Unlock()
	if !repeated {
		s.log.Warn("replication-serve", "error", msg)
	}
}
