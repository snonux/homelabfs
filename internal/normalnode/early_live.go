package normalnode

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// maxEarlyLive bounds the live messages of one session that wait for the peer's
// READY.
const maxEarlyLive = 64

// receive dispatches m. A live message that overtook its sender's READY, which
// travels on the control socket, waits for it and is then checked and handled
// in arrival order. Only the worker calls it. What waits ends with its session
// (forget).
func (s *SessionCarrier) receive(ctx context.Context, m inbound) error {
	if m.frame.Class == transport.Live && s.repl.awaitsPeerReady(m.session) {
		if s.hold(m) {
			return nil
		}
		_ = s.repl.auth.Check(m.on.peer, m.frame, transport.Incoming) // refuses it, not READY: the security event
		return fmt.Errorf("normalnode: more than %d live messages before READY: %w", maxEarlyLive, fsapi.Busy)
	}
	if err := s.dispatch(ctx, m); err != nil {
		return err
	}
	if !s.repl.SessionReady(m.session) {
		return nil
	}
	for _, m := range s.release(m.session) {
		if err := s.dispatch(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// hold keeps m until its session is READY and returns false if too many wait. A
// message whose registration ended meanwhile is discarded.
func (s *SessionCarrier) hold(m inbound) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.links[m.on.peer.Node] != m.on {
		return true
	}
	if len(s.early[m.session]) >= maxEarlyLive {
		return false
	}
	if s.early == nil {
		s.early = map[fsapi.UUID][]inbound{}
	}
	s.early[m.session] = append(s.early[m.session], m)
	return true
}

// release returns and forgets what waited on session id.
func (s *SessionCarrier) release(id fsapi.UUID) []inbound {
	s.mu.Lock()
	defer s.mu.Unlock()
	waited := s.early[id]
	delete(s.early, id)
	return waited
}

// awaitsPeerReady reports whether this side of a bound session sent its READY
// and lacks the peer's: only then can the peer already be READY, and send.
func (r *Replication) awaitsPeerReady(id fsapi.UUID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sessions[id]
	return ok && s.sentReady && !s.peerReady
}
