package normalnode

import (
	"bytes"
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// FormationLinks identifies the original launches' READY sessions for
// first formation. Compare registrations, even if an ID gets reused.
// The value is only a change detector. It grants no serving rights.
type FormationLinks struct{ peers [3]*session }

func (s RestartSessions) FormationLinks(m FormationManifest) (FormationLinks, bool) {
	r := s.Node.repl
	r.mu.Lock()
	defer r.mu.Unlock()
	var links FormationLinks
	if r.formationScopeLocked() != nil || m.Authority != r.hash || m.Supersedes != nil ||
		len(m.Members) != len(r.authority.Admitted) || r.excluded.Load() != nil {
		return links, false
	}
	count := 0
	for _, peer := range m.Members {
		if peer == r.local || (r.local != r.authority.Sequencer && peer != r.authority.Sequencer) {
			continue
		}
		for _, current := range r.sessions {
			if current.peer == peer && current.ready && r.auth.Permitted(peer) != 0 && count < len(links.peers) {
				links.peers[count] = current
				count++
				break
			}
		}
	}
	need := 1 // that with A
	if r.local == r.authority.Sequencer {
		need = len(m.Members) - 1
	}
	return links, count == need
}

// RepeatFormation rechecks the same completed first formation on the
// same launches. A requires all PREPARED votes on today's sessions.
// Another member just re-announces its preparation to A. Never write
// committed.json, prepare again, or report readiness on this path.
func (s RestartSessions) RepeatFormation(ctx context.Context, c FormationCommit, links FormationLinks) error {
	n := s.Node
	n.formationMu.Lock()
	defer n.formationMu.Unlock()
	a, hash, err := n.installedForFormation()
	if err != nil {
		return err
	}
	m := c.Manifest
	if err := n.member(m, a); err != nil {
		return err
	}
	if err := c.complete(); err != nil {
		return err
	}
	if err := n.prepared(ctx, m); err != nil {
		return err
	}
	if err := n.checkCommitted(ctx, m); err != nil {
		return err
	}
	if n.repl.local == a.Sequencer {
		if err := n.authenticated(a, hash, m); err != nil {
			return err
		}
	}
	if current, ok := s.FormationLinks(m); !ok || links != current || n.repl.Ready() != nil {
		return ErrNotReady
	}
	return links.deliver(ctx, n, m, a.Sequencer)
}

// CommitFormation is the ordered first commit. A session that supplied
// a vote must also carry the corresponding reply.
func (s RestartSessions) CommitFormation(ctx context.Context, c FormationCommit, links FormationLinks) error {
	return s.Node.commitFormation(ctx, c, &links)
}

// Capture the immutable carrier link *before* rechecking registrations.
// Sending by launch after the check could select a replacement socket
// that supplied no vote. Never hold either lock during socket I/O.
func (links FormationLinks) deliver(ctx context.Context, n *Node, m FormationManifest, a record.Launch) error {
	if n.carrier == nil {
		return ErrNotReady
	}
	h, err := m.Hash()
	if err != nil {
		return err
	}
	vote := record.FormationVote{Formation: m.Formation, Manifest: h, Phase: record.FormationPrepared}
	if n.repl.local == a {
		vote.Phase = record.FormationCommitted
	}
	for _, peer := range links.peers {
		if peer == nil {
			continue
		}
		l, err := n.carrier.link(peer.peer)
		if err != nil {
			return err
		}
		now, ok := (RestartSessions{Node: n}).FormationLinks(m)
		if !ok || links != now || peer.header != l.header {
			return ErrNotReady
		}
		raw, err := record.EncodeControl(record.NormalControl{Header: l.header, Payload: vote})
		if err != nil {
			return err
		}
		if err := n.carrier.send(ctx, l, transport.NormalControl, transport.Control, raw); err != nil {
			return err
		}
	}
	return nil
}

func (n *Node) checkCommitted(ctx context.Context, m FormationManifest) error {
	want, err := n.committedBytes(m)
	if err != nil {
		return err
	}
	got, err := n.formation.read(ctx, committedName)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return ErrNotFormable
	}
	return nil
}
