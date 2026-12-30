package normalnode

import (
	"bytes"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/transport"
)

type restartPeer struct {
	old, next record.UUID
	hash      record.Hash
}

// The single remote replica's immutable latch is written under r.mu,
// shared with Open. Transport checks may hold role locks acquired after
// r.mu in Manifest and therefore must never take r.mu themselves.
type restartLatch struct {
	node record.UUID
	peer restartPeer
}

func (r *Replication) exclusion(node record.UUID) restartPeer {
	if held := r.excluded.Load(); held != nil && held.node == node {
		return held.peer
	}
	return restartPeer{}
}

func (r *Replication) excluding(node record.UUID) bool { return r.exclusion(node).next.Valid() }

// RestartSessions is for a dedicated endpoint only. Its connections are
// never handed to a carrier. The installed authority is immutable in this
// replica-only deployment, with no transitions, clients, mesh or trimming.
type RestartSessions struct {
	Node *Node
	// Latched is called at A for each connection of a launch that it may take, and from
	// then on takes no other one. nil for none.
	Latched func()
}

func (s RestartSessions) Advertise() ([]byte, error) {
	return transport.EncodeNormalCapability(transport.NormalCapability{
		Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: transport.RestartFeatures,
	})
}

// Even reinstallation of the same bytes breaks continuity. A promise
// floor can stop the authority without changing its generation.
func (r *Replication) restartScopeLocked() bool {
	a := r.authority
	return !r.closed && a != nil && r.generation == 1 && !r.mesh && len(a.Admitted) == 3 &&
		len(a.Volumes) == 1 && slices.Equal(a.Admitted, a.Volumes[0].Replicas) && r.auth.Permitted(r.local) != 0
}

// Negotiate runs before the acceptor's final confirmation. No changed
// incarnation is installed as an ordinary session here. Only continuous A
// may attest to a discontinuity. Other peers see the new launch but have
// no grant or receipt role for this origin.
func (s RestartSessions) Negotiate(peer cluster.Identity, session record.UUID, descriptor []byte) error {
	latched, err := s.negotiate(peer, session, descriptor)
	if latched && s.Latched != nil {
		s.Latched()
	}
	return err
}

func (s RestartSessions) negotiate(peer cluster.Identity, session record.UUID, descriptor []byte) (latched bool, _ error) {
	want, err := s.Advertise()
	if err != nil || !bytes.Equal(want, descriptor) || !session.Valid() || !peer.Incarnation.Valid() {
		return false, ErrNotReady
	}
	r := s.Node.repl
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.authority
	if !r.restartScopeLocked() || peer.Cluster != a.Cluster || !slices.Contains(a.Admitted, peer.Node) || peer.Node == r.local.Node {
		return false, ErrNotReady
	}
	launch := record.Launch{Node: peer.Node, Incarnation: peer.Incarnation}
	if recovery.ScopeOf(*a, r.local.Node).Path == recovery.Restart {
		if launch == a.Sequencer || launch == a.OwnerPartner {
			return false, nil
		}
		return false, ErrNotReady
	}
	if recovery.ScopeOf(*a, peer.Node).Path != recovery.Restart {
		return false, ErrNotReady
	}
	if r.local == a.OwnerPartner {
		return false, nil
	}
	if r.local != a.Sequencer {
		return false, ErrNotReady
	}
	if c := s.Node.Carrier(); c != nil {
		if in := c.dispatching.Load(); in != nil && in.launch.Node == peer.Node {
			return false, ErrNotReady
		}
	}
	err = r.excludeLocked(launch)
	return err == nil, err
}

// A has pinned exactly one prior launch under this authority. Require its
// session to have drained. Open shares this lock and cannot race the latch.
// A failed final hello, unanswered status or lost connection leaves it set.
func (r *Replication) excludeLocked(peer record.Launch) error {
	old, ok := r.auth.Expected(peer.Node)
	if !ok || old == peer || r.auth.Permitted(old) == 0 || slices.Contains(r.left, peer) {
		return ErrNotReady
	}
	for _, active := range r.sessions {
		if active.peer.Node == peer.Node {
			return ErrNotReady
		}
	}
	x := restartPeer{old.Incarnation, peer.Incarnation, r.hash}
	held := restartLatch{node: peer.Node, peer: x}
	if prior := r.excluded.Load(); prior != nil && *prior != held {
		return ErrNotReady
	}
	r.excluded.Store(&held)
	return nil
}

// Check binds the STATUS exchange to the installed bytes and, on A,
// its independently pinned predecessor. No reply is possible from B.
func (s RestartSessions) Check(peer cluster.Identity, f transport.Frame, d transport.Direction) error {
	r := s.Node.repl
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.restartScopeLocked() || peer.Cluster != r.authority.Cluster || !f.Session.Valid() || len(f.Body) < 32 || !bytes.Equal(r.hash[:], f.Body[:32]) || f.Class != transport.Control || !f.Binding.Valid() ||
		f.Correlation != f.Session || f.Kind != transport.Status && f.Kind != transport.StatusReply {
		return ErrNotReady
	}
	reply := f.Kind == transport.StatusReply
	if r.local == r.authority.Sequencer {
		if reply && d == transport.Outgoing && len(f.Body) == 65 && (f.Body[32] == transport.RestartActivate || f.Body[32] == transport.RestartFinish) &&
			!r.excluding(peer.Node) && r.auth.Permitted(record.Launch{Node: peer.Node, Incarnation: peer.Incarnation}) != 0 {
			return nil
		}
		x := restartPeer{f.Binding, peer.Incarnation, r.hash}
		old := record.Launch{Node: peer.Node, Incarnation: f.Binding}
		// Behind the seal only what ends an open write is left to say.
		ends := len(f.Body) > 65 && (reply && f.Body[32] == transport.RestartEnd || !reply && f.Body[32] == transport.RestartFinish) &&
			r.auth.Permitted(record.Launch{Node: peer.Node, Incarnation: peer.Incarnation}) != 0
		if r.exclusion(peer.Node) == x && (ends || r.auth.Permitted(old) != 0) && reply == (d == transport.Outgoing) {
			return nil
		}
	} else if (record.Launch{Node: peer.Node, Incarnation: peer.Incarnation}) == r.authority.Sequencer && reply == (d == transport.Incoming) {
		return nil
	}
	return ErrNotReady
}

// Candidate returns a private copy for verification against A and coordination.
func (s RestartSessions) Candidate() (record.NormalAuthority, record.Hash, bool) {
	r := s.Node.repl
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.restartScopeLocked() {
		return record.NormalAuthority{}, record.Hash{}, false
	}
	a, h := *r.authority, r.hash
	raw, err := record.EncodeNormalAuthority(a)
	if err != nil {
		return record.NormalAuthority{}, record.Hash{}, false
	}
	copy, err := record.DecodeNormalAuthority(raw)
	return copy, h, err == nil
}
