package normalnode

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Formation votes on authenticated sessions (W1, task z45; spec
// Replication-protocol.md, "Authenticated formation (W1, z45)"). A vote is
// kept on the session it arrived on, under the session's authenticated peer
// launch, and ends with the session: a closed session, a reinstall (which
// drops every session) or a peer restart (a new launch needs a new session)
// forgets it. The vote's origin is never read from its body.

// formationVote keeps one inbound FORMATION_VOTE on session id. Formation
// needs readiness gating; without it the Authorizer already denies every
// vote (AdmitFormationVotes is called only by AttachReadiness), and this is
// the second guard: the vote is refused and the carrier closes the session.
// Before z45, kind 11 failed to decode; the end state (refused, session
// closed) is the same, the path and the recorded error are not. The header must
// be exactly the session's header reversed: the peer's launch as sender,
// this launch as receiver, this session and the installed authority. The
// carrier's Authorizer check binds the same header to the transport frame;
// this repeats it under the lock the vote is stored under.
func (r *Replication) formationVote(id fsapi.UUID, c record.NormalControl) error {
	v, ok := c.Payload.(record.FormationVote)
	if !ok {
		return fmt.Errorf("normalnode: %T is not a formation vote", c.Payload)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gate == nil {
		return errReadinessOff
	}
	s, err := r.sessionLocked(id)
	if err != nil {
		return err
	}
	if r.authority == nil || c.Header != reversed(s.header) {
		return fmt.Errorf("%w: formation vote header is not its session's", ErrNotFormable)
	}
	s.vote = &v
	return nil
}

// formationVotes returns the vote each bound session holds, by the
// session's authenticated peer launch, while hash is the installed
// authority's hash; otherwise none.
func (r *Replication) formationVotes(hash record.Hash) map[record.Launch]record.FormationVote {
	r.mu.Lock()
	defer r.mu.Unlock()
	votes := map[record.Launch]record.FormationVote{}
	if r.closed || r.authority == nil || r.hash != hash {
		return votes
	}
	for _, s := range r.sessions {
		if s.vote != nil {
			votes[s.peer] = *s.vote
		}
	}
	return votes
}
