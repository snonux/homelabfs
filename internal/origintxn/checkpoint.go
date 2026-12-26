package origintxn

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// CheckpointFacts is what a 5c checkpoint carries of this history at place
// (part 10, item 5): answers, identities, sessions, floors, affinity and the
// transactions that are still open.
func (r *Recovered) CheckpointFacts(place record.SelectedRef) record.MixedChain {
	m := record.MixedChain{Version: 1, Place: place, History: r.baseline, Affinity: append([]record.UUID{}, r.affinity...)}
	for _, s := range r.sessions {
		ms := record.MixedSession{Principal: s.id.Principal, Anchor: s.id.Anchor, Nonce: s.id.Nonce, Operation: s.operation, Creds: s.creds, Closed: s.closed}
		for _, f := range s.floors {
			ms.Floors = append(ms.Floors, record.MixedFloor{Operation: f.operation, Previous: f.previous, Floor: f.floor})
		}
		m.Sessions = append(m.Sessions, ms)
	}
	for _, t := range r.transactions {
		m.Identities = append(m.Identities, record.MixedIdentity{Operation: t.Operation, Origin: t.Origin})
		if t.Outcome != nil {
			m.Answers = append(m.Answers, record.MixedAnswer{ID: t.ID, Outcome: *t.Outcome})
			continue
		}
		m.Open = append(m.Open, record.MixedOpen{ID: t.ID, Operation: t.Operation, Commit: t.Commit, Code: t.Code})
	}
	for _, w := range append(append([]OwnWrite{}, r.own...), r.others...) {
		m.Identities = append(m.Identities, record.MixedIdentity{Operation: w.Operation, Origin: w.Origin})
	}
	return m
}

func proveCheckpoint(c record.MixedClosureCheckpoint) error {
	if c.Mixed.Version != 1 {
		return fmt.Errorf("%w: a checkpoint of a build before 5c is no recovery base", ErrUnsupported)
	}
	if _, err := record.EncodeMixedClosureCheckpoint(c); err != nil {
		return fmt.Errorf("%w: mixed checkpoint: %v", ErrUnsupported, err)
	}
	return nil
}

func (r *Recovered) matchesCheckpoint(c *record.MixedClosureCheckpoint) error {
	if c == nil {
		return nil
	}
	if c.Mixed.History != r.baseline {
		return fmt.Errorf("%w: the checkpoint's history digest is not the recovered one", ErrContradiction)
	}
	if c.Mixed.Place.Certificate != (record.NormalRef{}) && c.Manifest.Cut != c.Mixed.Place {
		return fmt.Errorf("%w: the checkpoint's place is not its cut", ErrContradiction)
	}
	return nil
}
