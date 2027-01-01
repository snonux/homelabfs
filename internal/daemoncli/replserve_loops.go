package daemoncli

import (
	"context"
	"fmt"
	"net/netip"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/transport"
)

// maxPendingPeers bounds the accepted half-sessions waiting for their other
// connection.
const maxPendingPeers = 16

// acceptedConn is what the pairing needs of an accepted *transport.Conn.
type acceptedConn interface {
	Info() transport.Info
	Close() error
}

// pendingSession is one peer's accepted control and live connections of a
// session not yet opened.
type pendingSession struct{ control, live acceptedConn }

func (p pendingSession) close() {
	for _, c := range []acceptedConn{p.control, p.live} {
		if c != nil {
			_ = c.Close()
		}
	}
}

// pendingSessions holds accepted half-sessions by authenticated peer, at
// most maxPendingPeers of them.
type pendingSessions map[fsapi.UUID]pendingSession

// add pairs c with its peer's pending half-session. A complete session is
// returned (ok) and no longer held. Otherwise the half-session is held,
// unless the bound is reached: then it is closed.
func (m pendingSessions) add(c acceptedConn) (pendingSession, bool) {
	peer := c.Info().Peer
	p, ok := pair(m[peer], c)
	delete(m, peer)
	switch {
	case ok:
		return p, true
	case p.control == nil && p.live == nil:
	case len(m) >= maxPendingPeers:
		p.close()
	default:
		m[peer] = p
	}
	return pendingSession{}, false
}

func (m pendingSessions) close() {
	for _, p := range m {
		p.close()
	}
}

// acceptLoop pairs each accepted control connection with the live
// connection of the same session and opens it on the carrier (OpenSocket)
// in a goroutine of its own, so a peer whose Open stalls holds no other
// accept. A newer connection of a peer replaces that peer's pending
// half-session; bulk connections go to the catch-up (all_origin_retention) or
// are closed. It returns once every open it started has returned.
func (s *replicationServe) acceptLoop(ctx context.Context) {
	pending := pendingSessions{}
	var opens sync.WaitGroup
	defer opens.Wait()
	defer pending.close()
	for {
		c, err := s.node.Transport().Accept(ctx)
		if err != nil {
			return // canceled or the endpoint closed
		}
		if s.catchUp != nil && c.Info().Class == transport.Bulk {
			s.catchUp.Serve(c)
			continue
		}
		if p, ok := pending.add(c); ok {
			opens.Go(func() { s.open(ctx, p) })
		}
	}
}

// pair adds c to p. It reports a complete session; a connection of another
// session or class replaces what p held, which is closed.
func pair(p pendingSession, c acceptedConn) (pendingSession, bool) {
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
	peer := p.control.Info().Peer
	control, ok := p.control.(*transport.Conn)
	live, ok2 := p.live.(*transport.Conn)
	link, err := normalnode.NewSocketLink(control, live)
	if !ok || !ok2 || err != nil {
		p.close()
		s.report("accepted session", peer, fmt.Errorf("not a normal socket session: %v", err))
		return
	}
	s.report("accepted session", peer, s.node.Carrier().OpenSocket(ctx, s.node.Cluster(), link))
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
	installed, err := s.followsSuccessor(ctx)
	if !installed && err == nil {
		installed, err = s.node.InstallAuthorityWithin(ctx)
	}
	if ctx.Err() != nil {
		return // a stop is no fault
	}
	s.report("authority", fsapi.UUID{}, err)
	s.report("phase slots", fsapi.UUID{}, s.node.LookGap())
	if taken, err := s.node.TakeSequencerJournals(ctx); ctx.Err() == nil { // of a node that is lost, for a takeover
		s.report("journals of the lost node", fsapi.UUID{}, err)
		if taken && !s.tookJournals {
			s.log.Info("this node has all journals of the lost node now. A takeover can go by them: make the plan again")
		}
		s.tookJournals = taken
	}
	if !installed || err != nil {
		return // without err there is none yet, which is no failure
	}
	s.report("base of the authority", fsapi.UUID{}, s.node.TakeLateBase()) // without it this node keeps copies all the same
	gone, err := s.node.DropOldBases()
	s.report("bases of earlier authorities", fsapi.UUID{}, err)
	if len(gone) > 0 {
		s.log.Info("the bases of authorities that are over were removed", "files", gone)
	}
	r := s.node.Replication()
	if s.recoveryEndpoint != nil && s.opts.restart {
		closure, _, ok := r.InstalledAuthority()
		status, known := s.node.Readiness().Status(closure)
		if !ok || !known || !status.Readiness().ServingReady {
			return
		}
	}
	now := time.Now()
	for _, peer := range r.DialPeers() {
		if _, ok := r.SessionWith(peer.Node); ok {
			s.report("dial", peer.Node, nil) // whichever side opened it
		} else if s.backoff.due(peer.Node, now) {
			err := s.dial(ctx, peer.Node)
			s.backoff.record(peer.Node, err, now, s.opts.tick, s.opts.maxBackoff)
			s.report("dial", peer.Node, err)
		}
	}
	if s.formation != nil {
		s.formation.step(ctx, s)
	}
	ready := r.Ready() == nil
	if ready { // a gate without a session is no news; one beside it stays
		s.report("origin", fsapi.UUID{}, r.OriginGate())
	}
	s.report("writes", fsapi.UUID{}, r.SlotWait())
	s.report("admission", fsapi.UUID{}, r.AdmissionWait())
	s.report("answers", fsapi.UUID{}, r.AnswersFault())
	s.reportLedger()
	s.report("first write", fsapi.UUID{}, r.FirstWriteWait())
	if ready != s.ready {
		s.ready = ready
		s.log.Info("replication READY changed", "ready", ready)
	}
}

// dial opens a control and a live connection to peer's first registry
// address and opens the session on the carrier.
func (s *replicationServe) dial(ctx context.Context, peer fsapi.UUID) error {
	addr, err := s.peerAddress(peer)
	if err != nil {
		return err
	}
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

// peerAddress is peer's first registry address at the configured port.
func (s *replicationServe) peerAddress(peer fsapi.UUID) (netip.AddrPort, error) {
	n, ok := s.registry.Node(peer)
	if !ok || len(n.Addresses) == 0 {
		return netip.AddrPort{}, fmt.Errorf("peer %s has no registry address", peer)
	}
	return netip.AddrPortFrom(n.Addresses[0], s.port), nil
}

// report takes the result of every try of op with peer (the zero peer is none),
// success included, and logs it as faultLog says.
func (s *replicationServe) report(op string, peer fsapi.UUID, err error) {
	s.faults.report(op, peer, err)
}

// logFault logs one failure, or the end of a fault when err is nil. Only
// faults calls it, and checkpointReport for a hang.
func (s *replicationServe) logFault(op string, peer fsapi.UUID, err error, suppressed int) {
	attrs := []any{"operation", op}
	if err != nil {
		attrs = []any{"error", op + ": " + err.Error()}
	}
	if peer != (fsapi.UUID{}) {
		attrs = append(attrs, "peer", peer.String())
	}
	if err == nil {
		s.log.Info("replication-serve fault ended", append(attrs, "suppressed_before", suppressed)...)
		return
	}
	s.log.Warn("replication-serve", suppressedAttr(attrs, suppressed)...)
}

// dialBackoff spaces the redials of a peer whose dial failed: after n
// consecutive failures the next dial waits tick*2^(n-1), capped at the
// maximum. A successful dial resets it. The dial loop alone uses it.
type dialBackoff struct {
	failures map[fsapi.UUID]int
	next     map[fsapi.UUID]time.Time
}

// due reports whether peer may be dialled at now.
func (b *dialBackoff) due(peer fsapi.UUID, now time.Time) bool {
	return !now.Before(b.next[peer])
}

// record notes the outcome of a dial of peer at now.
func (b *dialBackoff) record(peer fsapi.UUID, err error, now time.Time, tick, maxDelay time.Duration) {
	if b.failures == nil {
		b.failures, b.next = map[fsapi.UUID]int{}, map[fsapi.UUID]time.Time{}
	}
	if err == nil {
		delete(b.failures, peer)
		delete(b.next, peer)
		return
	}
	b.failures[peer]++
	b.next[peer] = now.Add(backoffDelay(b.failures[peer], tick, maxDelay))
}

// backoffDelay is tick*2^(failures-1), capped at maxDelay.
func backoffDelay(failures int, tick, maxDelay time.Duration) time.Duration {
	d := tick
	for i := 1; i < failures && d < maxDelay; i++ {
		d *= 2
	}
	return min(d, maxDelay)
}
