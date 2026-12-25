package normalnode

// The rights of a node that serves (T6 slice 6e, task ad5;
// docs/spec/Takeover/14-the-rights-of-a-serving-node.md). Only with
// ReplicationConfig.Takeover; without it there are none and no role asks for one.

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// servingRights are what one authority gives this launch. Nobody stops them before slice 6i
// gives them to the takeover steps.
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

// rightsUnder makes the rights of this launch under authority, none of them stopped.
func (n *Node) rightsUnder(authority record.NormalAuthority, hash record.Hash) ([]*fence.Participant, error) {
	id := n.lifetime.Identity()
	var out []*fence.Participant
	for _, key := range participant.Rights(authority, hash, record.Launch{Node: id.Node, Incarnation: id.Incarnation}) {
		right, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: key}, Predecessor: authority, Store: n.promises, Grants: n.grants})
		if err != nil {
			return nil, err
		}
		out = append(out, right)
	}
	return out, nil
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

// errRunsWithoutRights: the transaction service does not hold the rights yet (C36).
var errRunsWithoutRights = fmt.Errorf("normalnode: transactions beside a takeover, which could not stop them: %w", fsapi.Unsupported)
