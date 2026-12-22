package nfsfront

import "sync/atomic"

// Stats is a read-only observation of one server (task 855, NFS5): the
// counters only ever grow, Open is the number of connections served now.
// Reading it takes no lock a call needs and changes nothing a client sees.
// It is local observation, not authority: no field opens a gate.
type Stats struct {
	// Open is the number of connections being served now.
	Open uint64 `json:"open"`
	// Accepted counts connections admitted and served.
	Accepted uint64 `json:"accepted"`
	// Refused counts connections from a peer that is not the allowed client
	// or uses an unreserved source port; Limited those refused at the
	// connection limit. Neither ever reached a call.
	Refused uint64 `json:"refused"`
	Limited uint64 `json:"limited"`
	// Calls counts RPC records read; Jukebox the volume calls answered
	// NFS3ERR_JUKEBOX because the authority was not serving or the view's
	// claim was not verified; Dropped the
	// replies dropped because the authority was revoked while the call ran.
	Calls   uint64 `json:"calls"`
	Jukebox uint64 `json:"jukebox"`
	Dropped uint64 `json:"dropped"`
}

// counters are the Server's Stats counters.
type counters struct {
	open, accepted, refused, limited, calls, jukebox, dropped atomic.Uint64
}

// Stats returns the current counters.
func (s *Server) Stats() Stats {
	n := &s.counters
	return Stats{Open: n.open.Load(), Accepted: n.accepted.Load(), Refused: n.refused.Load(), Limited: n.limited.Load(),
		Calls: n.calls.Load(), Jukebox: n.jukebox.Load(), Dropped: n.dropped.Load()}
}
