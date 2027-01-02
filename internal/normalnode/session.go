package normalnode

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/authz"
)

// Session establishment (Replication-protocol.md:53-61). One session moves
// through Open (authenticated negotiation binding both live incarnations),
// the exchange of SessionManifest frames (cuts, durable sources, unresolved
// grants, retained acceptances and missing dependencies) and the exchange of
// SessionReady frames naming both exact manifests. A side that still misses a
// dependency cannot send READY; a manifest is never replaced on a session, so
// it reconnects under a new session ID once the dependency arrived. A new
// session never imports readiness from a predecessor.

// Session credits offered in every manifest: one complete grant cycle, the
// minimum record.CheckSessionReady accepts.
const (
	creditMessages   = 1
	creditOperations = 1
	creditBytes      = record.MaxFrame
)

// ErrDependencyMissing reports that the local manifest names a missing
// dependency, so this side may not send READY on the session.
var ErrDependencyMissing = errors.New("normalnode: missing dependency gates READY")

type session struct {
	peer          record.Launch
	local, remote []byte // exact manifest frames
	header        record.ControlHeader
	capability    [24]byte // the HFSNCAP descriptor the session negotiated
	sentReady     bool
	peerReady     bool
	ready         bool
	checked       bool // the peer said that it looked for earlier data (peerChecked)
	// vote is the peer's latest FORMATION_VOTE on this session (W1, z45),
	// or nil; it ends with the session.
	vote *record.FormationVote
}

// Open binds a new session with an authenticated peer under the installed
// authority (authz Negotiate). Any earlier session of that peer node closes.
func (r *Replication) Open(peer cluster.Identity, id fsapi.UUID, descriptor []byte) error {
	r.mu.Lock()
	if r.closed || r.authority == nil || r.excluding(peer.Node) {
		r.mu.Unlock()
		return fmt.Errorf("%w: no installed authority", ErrNotReady)
	}
	launch := record.Launch{Node: peer.Node, Incarnation: peer.Incarnation}
	var dropped []fsapi.UUID
	if err := r.auth.Negotiate(peer, id, descriptor); err != nil {
		r.mu.Unlock()
		return err
	}
	for old, s := range r.sessions {
		if s.peer.Node == launch.Node {
			delete(r.sessions, old)
			r.noteEndedLocked(old)
			dropped = append(dropped, old)
		}
	}
	s := &session{peer: launch, header: record.ControlHeader{Authority: r.hash, Closure: r.authority.Closure, Sender: r.local, Receiver: launch, Session: id}}
	copy(s.capability[:], descriptor) // Negotiate accepted these exact bytes
	r.sessions[id] = s
	hooks := r.hooksLocked()
	r.mu.Unlock()
	notify(hooks, dropped)
	return nil
}

// CloseSession drops a closed transport session: its binding, its READY and
// every per-session hook state (OnSessionClose).
func (r *Replication) CloseSession(id fsapi.UUID) {
	r.mu.Lock()
	_, ok := r.sessions[id]
	delete(r.sessions, id)
	if ok {
		r.noteEndedLocked(id)
	}
	r.auth.Drop(id)
	hooks := r.hooksLocked()
	r.mu.Unlock()
	if ok {
		notify(hooks, []fsapi.UUID{id})
	}
}

// Manifest returns this side's SessionManifest frame for a bound session. It
// is built once per session from Dependencies.
func (r *Replication) Manifest(id fsapi.UUID) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.sessionLocked(id)
	if err != nil {
		return nil, err
	}
	if s.local != nil {
		return s.local, nil
	}
	c, err := r.coverageLocked(s.peer)
	if err != nil {
		return nil, err
	}
	if _, err := r.auth.Advertise(); err != nil { // the authority may have closed since Open
		return nil, fmt.Errorf("normalnode: runtime capability: %w", err)
	}
	m := record.SessionManifest{Capability: s.capability, Roles: uint8(r.auth.Permitted(r.local)), Selected: c.Selected, Visible: c.Visible, Sources: c.Sources,
		Unresolved: c.Unresolved, Retained: c.Retained, Missing: c.Missing,
		CreditMessages: creditMessages, CreditBytes: creditBytes, CreditOperations: creditOperations}
	raw, err := record.EncodeControl(record.NormalControl{Header: s.header, Payload: m})
	if err != nil {
		return nil, err
	}
	s.local = raw
	return raw, nil
}

// PeerManifest verifies and records the peer's SessionManifest frame and
// declares both role sets (authz Declare).
func (r *Replication) PeerManifest(id fsapi.UUID, raw []byte) error {
	c, err := record.DecodeControl(raw)
	if err != nil {
		return err
	}
	m, ok := c.Payload.(record.SessionManifest)
	if !ok {
		return fmt.Errorf("normalnode: not a session manifest")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.sessionLocked(id)
	switch {
	case err != nil:
		return err
	case s.remote != nil:
		return fmt.Errorf("normalnode: session manifest already received")
	case c.Header != reversed(s.header):
		return fmt.Errorf("normalnode: manifest not bound to this session")
	case m.Capability != s.capability:
		return fmt.Errorf("normalnode: manifest names another capability than the session's")
	}
	if err := r.auth.Declare(id, r.auth.Permitted(r.local), authz.Role(m.Roles)); err != nil {
		return err
	}
	s.remote = append([]byte(nil), raw...)
	return nil
}

// LocalReady returns this side's SessionReady frame once both manifests are
// exchanged and the local manifest misses nothing.
func (r *Replication) LocalReady(id fsapi.UUID) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.sessionLocked(id)
	if err != nil {
		return nil, err
	}
	if s.local == nil || s.remote == nil {
		return nil, fmt.Errorf("normalnode: manifests not exchanged")
	}
	ready := record.NormalControl{Header: s.header, Payload: record.SessionReady{Local: sha256.Sum256(s.local), Peer: sha256.Sum256(s.remote)}}
	if err := record.CheckSessionReady(ready, s.local, s.remote); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDependencyMissing, err)
	}
	raw, err := record.EncodeControl(ready)
	if err != nil {
		return nil, err
	}
	s.sentReady = true
	return raw, r.markLocked(id, s)
}

// PeerReady verifies the peer's SessionReady frame against both exact
// manifests. The session is READY once both sides' READY are exchanged.
func (r *Replication) PeerReady(id fsapi.UUID, raw []byte) error {
	ready, err := record.DecodeControl(raw)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.sessionLocked(id)
	if err != nil {
		return err
	}
	if s.local == nil || s.remote == nil {
		return fmt.Errorf("normalnode: manifests not exchanged")
	}
	if err := record.CheckSessionReady(ready, s.remote, s.local); err != nil {
		return err
	}
	s.peerReady = true
	return r.markLocked(id, s)
}

// SessionReady reports whether a bound session is READY.
func (r *Replication) SessionReady(id fsapi.UUID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sessions[id]
	return ok && s.ready
}

func (r *Replication) markLocked(id fsapi.UUID, s *session) error {
	if !s.sentReady || !s.peerReady || s.ready {
		return nil
	}
	if err := r.buildOriginLocked(id, s); err != nil {
		return err
	}
	if err := r.auth.MarkReady(id); err != nil {
		return err
	}
	s.ready = true
	if a := r.authority; a != nil && (s.peer.Node == a.Sequencer.Node || s.peer.Node == a.OwnerPartner.Node) && !slices.Contains(r.pairReady, r.hash) {
		r.pairReady = append(r.pairReady, r.hash)
	}
	r.confirmLocked(s)
	return nil
}

// PairWasReady: under this authority a session with the sequencer or the partner was READY here once. At one of these two it is the
// other one, so both were ready for each other. It stays true when the session ends, and as another authority follows.
func (r *Replication) PairWasReady(authority record.Hash) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.pairReady, authority)
}

// buildOriginLocked builds this node's origin when s is its first READY
// session with its memory recipient M (A for O != A, B for O = A). A later one
// returns to that origin.
func (r *Replication) buildOriginLocked(id fsapi.UUID, s *session) error {
	if r.roles == nil || s.peer != r.memoryRecipientLocked() || r.leavesJournal(*r.authority, r.hash) {
		return nil
	}
	if built, err := r.roles.originReturns(r.hash, id, s.remote); built || err != nil {
		return err
	}
	return r.roles.buildOrigin(*r.authority, r.hash, id)
}

// sessionHeader is the control header of a bound session, local to peer.
func (r *Replication) sessionHeader(id fsapi.UUID) (record.ControlHeader, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.sessionLocked(id)
	if err != nil {
		return record.ControlHeader{}, err
	}
	return s.header, nil
}

func (r *Replication) sessionLocked(id fsapi.UUID) (*session, error) {
	s, ok := r.sessions[id]
	if r.closed || !ok {
		return nil, fmt.Errorf("normalnode: session not bound")
	}
	return s, nil
}

func reversed(h record.ControlHeader) record.ControlHeader {
	h.Sender, h.Receiver = h.Receiver, h.Sender
	return h
}
