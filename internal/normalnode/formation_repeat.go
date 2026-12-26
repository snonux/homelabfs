package normalnode

import (
	"bytes"
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// FormationLinks identifies the original launches' READY sessions for
// first formation. Compare registrations, even if an ID gets reused.
// The value is only a change detector. It grants no serving rights.
type FormationLinks struct{ peers [2]*session }

func (s RestartSessions) FormationLinks(m FormationManifest) (FormationLinks, bool) {
	r := s.Node.repl
	r.mu.Lock()
	defer r.mu.Unlock()
	var links FormationLinks
	if !r.restartScopeLocked() || m.Authority != r.hash || m.Supersedes != nil ||
		len(m.Members) != 3 || r.excluded.Load() != nil {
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
	return links, count == 2 && r.local == r.authority.Sequencer || count == 1 && r.local != r.authority.Sequencer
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
	if n.repl.local != a.Sequencer {
		return n.sendVote(ctx, a.Sequencer, m, record.FormationPrepared)
	}
	var errs []error
	for _, peer := range m.Members {
		if peer != a.Sequencer {
			errs = append(errs, n.sendVote(ctx, peer, m, record.FormationCommitted))
		}
	}
	return errors.Join(errs...)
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
