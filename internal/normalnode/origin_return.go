package normalnode

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// An origin after its session with its memory recipient M ended (task 1d5;
// Replication-protocol part 2, "An origin after its session").

// originReturns gives this install's origin, if it has one, the next READY
// session with M, whose manifest is manifest. The caller checked that the peer
// is the launch that the installed authority names as M. An origin that may not
// go on (origin.Return) stays gated; the session is READY all the same, for
// reads, and OriginGate says why.
func (s *roleState) originReturns(hash record.Hash, session fsapi.UUID, manifest []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.origin
	if o == nil || o.hash != hash {
		return false, nil
	}
	c, err := record.DecodeControl(manifest)
	if err != nil {
		return true, err
	}
	m, ok := c.Payload.(record.SessionManifest)
	if !ok {
		return true, fmt.Errorf("normalnode: not a session manifest")
	}
	// The hook of the session before may still be on its way (sessionClosed).
	o.origin.Away(o.session)
	cut := m.Selected
	if s.cfg.runs != nil && s.closure != nil && s.closure.hash == hash {
		// A's own origin, whose M is B (part 8 of the transactions, item 6). B's manifest names
		// the cut of B's copy of the volume, not what its memory role holds, so it says nothing
		// about what B acknowledged. That is B's word of the order: a B that lost what it held
		// says so, and A then gives no grant of its own. What A published to itself is A's word.
		cut = o.origin.Newest()
	}
	if o.origin.Return(session, cut) == nil {
		o.session = session
		if own := s.own.Load(); own != nil { // A's: the session is all that is new
			h := *own
			h.Session = session
			s.own.Store(&h)
		}
	}
	return true, nil
}

// OriginGate returns why this node's origin takes no work although it is built,
// or nil.
func (r *Replication) OriginGate() error {
	o, err := r.Origin()
	if err != nil {
		return nil
	}
	return o.Blocked()
}

// requestRefused tells the origin of A's final denial of its request. A reply
// that belongs to no request of the current session changes nothing.
func (r *Replication) requestRefused(c record.NormalControl) {
	if o, err := r.admitOrigin(c.Header); err == nil {
		o.Refused(c)
	}
}
