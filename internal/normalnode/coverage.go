package normalnode

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// AttachRoles attaches this lifetime's role state (RoleConfig) before any
// authority is installed. It becomes A's read source, the session coverage
// (in place of test-provided Dependencies) and the origin built on READY.
// Owner default (standing rule): role state and test coverage or a separate
// read source are exclusive, and role state is attached once.
func (r *Replication) AttachRoles(c RoleConfig) error {
	if err := c.check(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.closed || r.roles != nil || r.source != nil || r.deps != nil:
		return fmt.Errorf("normalnode: role state closed, attached twice or with other coverage or reads")
	case r.authority != nil:
		return fmt.Errorf("normalnode: attach role state before the authority is installed")
	}
	r.order.repl = r
	r.roles = &roleState{cfg: c, local: r.local, order: &r.order}
	r.source = r.roles
	return nil
}

// coverageLocked is this side's manifest content for a session with peer:
// from role state when attached, else from Dependencies.
func (r *Replication) coverageLocked(peer record.Launch) (Coverage, error) {
	if r.roles != nil {
		c, err := r.roles.coverage(r.hash, r.local == r.authority.Sequencer)
		if j, ok := r.roles.cfg.Journals.(interface{ Shared() *SharedJournals }); ok && err == nil {
			c.Sources = j.Shared().frames.begun(originStream(*r.authority, r.local.Node, r.roles.cfg.Journal))
		}
		return c, err
	}
	if r.deps == nil {
		return Coverage{}, fmt.Errorf("%w: no role state attached", ErrNotReady)
	}
	return r.deps.Coverage(peer)
}

// shownCut is the newest cut that A's view shows, as far as newest, the
// newest of A's log. The log has a cut shortly before the view shows it, and
// takes it back if the view refuses (publishingView). So such a cut is
// selected, but a replica must not take it as published.
//
// The caller reads shown from the view before it reads the log, which has
// each cut first. So shown is never ahead of newest. It takes no lock of the
// view, which may wait for a peer that needs this manifest (Store.Shown).
func shownCut(shown *record.SelectedRef, newest record.SelectedRef) *record.SelectedRef {
	if shown == nil || shown.Slot.Authority != newest.Slot.Authority || shown.Slot.Serial > newest.Slot.Serial {
		return nil
	}
	return shown
}

// coverage derives a session manifest from real role state: on A the newest
// cut of its PUBLISHED history as selected, the one its view shows as visible, and on
// every node the grants its origin staged that are not yet selected. A
// that has no closure for the installed authority cannot build a manifest.
// Retained acceptances and missing dependencies wait for the reconciliation
// work (RC/W); none is reported, so nothing is claimed that is not held.
func (s *roleState) coverage(hash record.Hash, sequencer bool) (Coverage, error) {
	var c Coverage
	if sequencer {
		cl, err := s.closureFor(hash)
		if err != nil {
			return Coverage{}, err
		}
		shown := cl.view.Shown()
		if cut, ok := cl.published.Newest(); ok {
			c.Selected, c.Visible = &cut, shownCut(shown, cut)
		}
	}
	if o, err := s.originFor(hash); err == nil {
		c.Unresolved = sortRefs(o.Unresolved())
	}
	return c, nil
}

// sortRefs orders refs canonically (stream, sequence, then the rest).
func sortRefs(refs []record.NormalRef) []record.NormalRef {
	out := slices.Clone(refs)
	slices.SortFunc(out, func(x, y record.NormalRef) int {
		return cmp.Or(bytes.Compare(x.Stream.Origin[:], y.Stream.Origin[:]), bytes.Compare(x.Stream.Journal[:], y.Stream.Journal[:]),
			cmp.Compare(x.Sequence, y.Sequence), bytes.Compare(x.SHA256[:], y.SHA256[:]))
	})
	return slices.Compact(out)
}
