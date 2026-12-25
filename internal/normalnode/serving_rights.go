package normalnode

// The rights of a node that serves (T6 slice 6e, task ad5;
// docs/spec/Takeover/14-the-rights-of-a-serving-node.md). Only with
// ReplicationConfig.Takeover; without it there are none and no role asks for one.

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// servingRights are what one authority gives this launch. The takeover steps have the same ones
// (Node.rightsUnder), and refuse every ask under an authority that serves before slice 6i-5b.
type servingRights []*fence.Participant

// of returns the right of one kind.
func (s servingRights) of(kind fence.Kind) (*fence.Participant, error) {
	for _, r := range s {
		if r.Domain().Kind == kind {
			return r, nil
		}
	}
	return nil, fmt.Errorf("%w: the authority gives this launch no right %s", ErrNotReady, kind)
}

// rightsUnder is the one set of rights of this launch under authority, for its life: the roles that
// serve, the steps of a held node and those that an install brings along all get these objects.
func (n *Node) rightsUnder(authority record.NormalAuthority, hash record.Hash) ([]*fence.Participant, error) {
	n.rightsMu.Lock()
	defer n.rightsMu.Unlock()
	if out, made := n.rights[hash]; made {
		return out, nil
	}
	out, err := n.makeRights(authority, hash)
	if err != nil {
		return nil, err
	}
	if n.rights == nil {
		n.rights = map[record.Hash][]*fence.Participant{}
	}
	n.rights[hash] = out
	return out, nil
}

// speaks: once it serves this node can say what it wrote, and its roles have the rights that a step stops.
// Without that it has no steps beside an authority.
func (n *Node) speaks() bool {
	if n.repl.roles == nil || n.repl.roles.cfg.rights == nil {
		return false
	}
	_, shared := n.repl.roles.cfg.Journals.(*SharedJournals)
	return shared
}

// makeRights makes them, none of them stopped.
func (n *Node) makeRights(authority record.NormalAuthority, hash record.Hash) ([]*fence.Participant, error) {
	id, issued := n.lifetime.Identity(), n.issuedUnder(hash)
	var out []*fence.Participant
	for _, key := range participant.Rights(authority, hash, record.Launch{Node: id.Node, Incarnation: id.Incarnation}) {
		cfg := fence.ParticipantConfig{Domain: fence.Domain{Key: key}, Predecessor: authority, Store: n.promises, Grants: n.grants}
		if key.Kind == fence.SequencerGate {
			cfg.Flush = issuedFrontier{issued}
		}
		right, err := fence.NewParticipant(cfg)
		if err != nil {
			return nil, err
		}
		out = append(out, right)
	}
	return out, nil
}

// issuedFrontier is the count of A's grants for its right. A grant with an uncertain end has the
// name that a refusal knows (C55).
type issuedFrontier struct{ *sequencer.Issued }

func (f issuedFrontier) Flush(ctx context.Context) (uint64, error) {
	through, err := f.Issued.Flush(ctx)
	if errors.Is(err, sequencer.ErrIssuedUnknown) {
		err = fmt.Errorf("%w: %w", participant.ErrUncertain, err)
	}
	return through, err
}

// grantsOf is the count behind a right of A, or nil.
func grantsOf(right *fence.Participant) *sequencer.Issued {
	switch f := right.Flusher().(type) {
	case issuedFrontier:
		return f.Issued
	case *sequencer.Issued:
		return f
	}
	return nil
}

// issuedUnder is the one count of A's grants under an authority, for the life of this launch:
// every right of A answers from it, and every role of A counts in it.
func (n *Node) issuedUnder(hash record.Hash) *sequencer.Issued {
	n.issuedMu.Lock()
	defer n.issuedMu.Unlock()
	if n.issued == nil {
		n.issued = map[record.Hash]*sequencer.Issued{}
	}
	if n.issued[hash] == nil {
		n.issued[hash] = new(sequencer.Issued)
	}
	return n.issued[hash]
}

// takeRights gives the roles the rights under authority before any of them is built. An
// authority keeps those that it had, also stopped ones, whatever was installed in between.
func (s *roleState) takeRights(authority record.NormalAuthority, hash record.Hash) error {
	if s.cfg.rights == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rights[hash] != nil {
		return nil
	}
	all, err := s.cfg.rights(authority, hash)
	if err != nil {
		return err
	}
	if s.rights == nil {
		s.rights = map[record.Hash]servingRights{}
	}
	s.rights[hash] = append(servingRights{}, all...)
	return nil
}
