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

func (r *Replication) excluding(node record.UUID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.excluded[node].next.Valid()
}

// RestartSessions is for a dedicated endpoint only. Its connections are
// never handed to a carrier. The installed authority is immutable in this
// replica-only deployment, with no transitions, clients, mesh or trimming.
type RestartSessions struct{ Node *Node }

func (s RestartSessions) Advertise() ([]byte, error) {
	return transport.EncodeNormalCapability(transport.NormalCapability{
		Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: transport.RestartFeatures,
	})
}

// Negotiate runs before the acceptor's final confirmation. No changed
// incarnation is installed as an ordinary session here. Only continuous A
// may attest to a discontinuity. Other peers see the new launch but have
// no grant or receipt role for this origin.
func (s RestartSessions) Negotiate(peer cluster.Identity, session record.UUID, descriptor []byte) error {
	want, err := s.Advertise()
	if err != nil || !bytes.Equal(want, descriptor) || !session.Valid() || !peer.Incarnation.Valid() {
		return ErrNotReady
	}
	r := s.Node.repl
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.authority
	if r.closed || a == nil || r.mesh || peer.Cluster != a.Cluster || !slices.Contains(a.Admitted, peer.Node) || peer.Node == r.local.Node {
		return ErrNotReady
	}
	launch := record.Launch{Node: peer.Node, Incarnation: peer.Incarnation}
	if recovery.ScopeOf(*a, r.local.Node).Path == recovery.Restart {
		if launch == a.Sequencer || launch == a.OwnerPartner {
			return nil
		}
		return ErrNotReady
	}
	if recovery.ScopeOf(*a, peer.Node).Path != recovery.Restart {
		return ErrNotReady
	}
	if r.local == a.OwnerPartner {
		return nil
	}
	if r.local != a.Sequencer {
		return ErrNotReady
	}
	return r.excludeLocked(launch)
}

// A has pinned exactly one prior launch under this authority. Require its
// session to have drained. Open shares this lock and cannot race the latch.
// A failed final hello, unanswered status or lost connection leaves it set.
func (r *Replication) excludeLocked(peer record.Launch) error {
	old, ok := r.auth.Expected(peer.Node)
	if !ok || old == peer {
		return ErrNotReady
	}
	for _, active := range r.sessions {
		if active.peer.Node == peer.Node {
			return ErrNotReady
		}
	}
	x := restartPeer{old.Incarnation, peer.Incarnation, r.hash}
	if prior, ok := r.excluded[peer.Node]; ok && prior != x {
		return ErrNotReady
	}
	if r.excluded == nil {
		r.excluded = make(map[record.UUID]restartPeer)
	}
	r.excluded[peer.Node] = x
	return nil
}

// Check binds the STATUS exchange to the installed bytes and, on A,
// its independently pinned predecessor. No reply is possible from B.
func (s RestartSessions) Check(peer cluster.Identity, f transport.Frame, d transport.Direction) error {
	r := s.Node.repl
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.authority == nil || !bytes.Equal(r.hash[:], f.Body) || f.Class != transport.Control || !f.Binding.Valid() ||
		f.Correlation != f.Session || f.Kind != transport.Status && f.Kind != transport.StatusReply {
		return ErrNotReady
	}
	reply := f.Kind == transport.StatusReply
	if r.local == r.authority.Sequencer {
		x := restartPeer{f.Binding, peer.Incarnation, r.hash}
		if r.excluded[peer.Node] == x && reply == (d == transport.Outgoing) {
			return nil
		}
	} else if (record.Launch{Node: peer.Node, Incarnation: peer.Incarnation}) == r.authority.Sequencer && reply == (d == transport.Incoming) {
		return nil
	}
	return ErrNotReady
}

// Candidate returns a private copy for verification against A and coordination.
func (s RestartSessions) Candidate() (record.NormalAuthority, record.Hash, bool) {
	a, h, ok := s.Node.repl.installed()
	if !ok {
		return a, h, false
	}
	raw, err := record.EncodeNormalAuthority(a)
	if err != nil {
		return record.NormalAuthority{}, record.Hash{}, false
	}
	copy, err := record.DecodeNormalAuthority(raw)
	return copy, h, err == nil
}
