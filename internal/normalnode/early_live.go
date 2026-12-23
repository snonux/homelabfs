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
// in arrival order. Only the worker calls it.
func (s *SessionCarrier) receive(ctx context.Context, m inbound) error {
	if m.frame.Class == transport.Live && s.repl.awaitsPeerReady(m.session) {
		s.dropEarly()
		if len(s.early[m.session]) >= maxEarlyLive {
			return fmt.Errorf("normalnode: more than %d live messages before READY: %w", maxEarlyLive, fsapi.Busy)
		}
		if s.early == nil {
			s.early = map[fsapi.UUID][]inbound{}
		}
		s.early[m.session] = append(s.early[m.session], m)
		return nil
	}
	if err := s.dispatch(ctx, m); err != nil {
		return err
	}
	if len(s.early[m.session]) == 0 || !s.repl.SessionReady(m.session) {
		return nil
	}
	waited := s.early[m.session]
	delete(s.early, m.session)
	for _, m := range waited {
		if err := s.dispatch(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// dropEarly forgets the messages of sessions that ended.
func (s *SessionCarrier) dropEarly() {
	for id := range s.early {
		if _, ok := s.current(id); !ok {
			delete(s.early, id)
		}
	}
}

// awaitsPeerReady reports whether this side of a bound session sent its READY
// and lacks the peer's: only then can the peer already be READY, and send.
func (r *Replication) awaitsPeerReady(id fsapi.UUID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sessions[id]
	return ok && s.sentReady && !s.peerReady
}
