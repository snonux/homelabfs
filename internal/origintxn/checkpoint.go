package origintxn

import (
	"bytes"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// CheckpointFacts is what a 5c checkpoint carries of this history at place
// (part 10, item 5): answers, identities, sessions, floors, affinity, the
// transactions that are still open and the highest serial of each authority. place is
// the last slot of the last authority of the history. After a Start only StartFacts knows
// what is below it: the version of these is zero then, which no checkpoint can have.
func (r *Recovered) CheckpointFacts(place record.SelectedRef) record.MixedChain {
	if r.below != nil {
		return record.MixedChain{}
	}
	return r.facts(place)
}

func (r *Recovered) facts(place record.SelectedRef) record.MixedChain {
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
	m.Highest = slices.SortedFunc(slices.Values(r.highest), func(a, b record.AuthoritySerial) int { return bytes.Compare(a.Authority[:], b.Authority[:]) })
	// An authority that ended before its first grant has none, and the format no zero.
	m.Highest = slices.DeleteFunc(m.Highest, func(s record.AuthoritySerial) bool { return s.Serial == 0 })
	return m
}

// highest is the highest serial that a grant of the authority has in the evidence, chosen
// or not: no later generation may be one that such a slot could have shown.
func (c *lineage) highest() (serial uint64) {
	if c.from != nil {
		serial = c.from.highest
	}
	for _, g := range c.grants {
		serial = max(serial, g.header.Slot.Serial)
	}
	for _, g := range c.ledger {
		serial = max(serial, g.header.Slot.Serial)
	}
	return serial
}

func proveCheckpoint(c record.MixedClosureCheckpoint) error {
	if c.Mixed.Version == 3 {
		return fmt.Errorf("%w: a start inside an authority is proven by the prefix that it is made from", ErrUnsupported)
	}
	if c.Mixed.Version != 1 && c.Mixed.Version != 2 {
		return fmt.Errorf("%w: a checkpoint of a build before 5c is no recovery base", ErrUnsupported)
	}
	if _, err := record.EncodeMixedClosureCheckpoint(c); err != nil {
		return fmt.Errorf("%w: mixed checkpoint: %v", ErrUnsupported, err)
	}
	return nil
}

// CheckpointEffects is the length of the verified prefix of Effects. It is
// zero without a checkpoint, or when no operation at the cut changed an image.
func (r *Recovered) CheckpointEffects() int { return r.checkpointEffects }

// CheckpointAuthority is the index of the verified checkpoint's authority in
// RecoverInput.Predecessors. It says nothing without a checkpoint.
func (r *Recovered) CheckpointAuthority() int { return r.checkpointAt }

// checkCheckpoint verifies the checkpoint at the end of its authority c, over the history
// of c and of every authority before it, before incorporating later answers, retirements
// or closures of open transactions. A later result takes effect at its own
// slot, even if the claim was already present at the checkpoint. What the authorities
// before c left (sessions, answers, open transactions, their serials) is in no frame of
// the manifest, so only this comparison with their journals proves it.
func (r *Recovered) checkCheckpoint(in RecoverInput, c *lineage) error {
	if err := r.close(); err != nil {
		return err
	}
	if err := c.checkpointEnd(in); err != nil {
		return err
	}
	cp := *in.Checkpoint
	want, err := r.wanted(cp)
	if err != nil {
		return err
	}
	// Compare the canonical forms, including every answer, session, floor,
	// identity and open transaction. Empty and nil slices encode alike.
	a, err := record.MixedClosureCheckpointDigest(cp)
	if err != nil {
		return err
	}
	b, err := record.MixedClosureCheckpointDigest(record.MixedClosureCheckpoint{Manifest: cp.Manifest, Mixed: want})
	if err != nil || a != b {
		return fmt.Errorf("%w: mixed facts differ from recovered history", ErrContradiction)
	}
	r.checkpointEffects = len(r.Effects())
	return nil
}

func (c *lineage) checkpointEnd(in RecoverInput) error {
	m := in.Checkpoint.Manifest
	a := c.authority
	n := len(c.cut)
	if m.Authority != c.hash || m.Cluster != a.Cluster || m.Closure != a.Closure || n == 0 || len(m.Slots) != n || len(m.Volumes) != len(a.Volumes) {
		return fmt.Errorf("%w: checkpoint of another closure, authority or cut", ErrContradiction)
	}
	if m.Predecessor != nil || len(m.Unresolved)+len(m.Graph)+len(m.Results)+len(m.Policies) > 0 || m.Promise != nil {
		return fmt.Errorf("%w: mixed recovery needs a checkpoint that is complete in itself", ErrUnsupported)
	}
	last := m.Slots[n-1]
	if m.Cut != (record.SelectedRef{Slot: c.grants[c.cut[n-1].Grant].header.Slot, Certificate: last.Selection}) || m.IssuedThrough != m.Cut.Slot.Serial {
		return fmt.Errorf("%w: checkpoint is not at the last selection", ErrContradiction)
	}
	if last.Result == nil {
		return fmt.Errorf("%w: checkpoint has no result for its final selection", ErrUnsupported)
	}
	if len(c.ledger) != n {
		return fmt.Errorf("%w: mixed checkpoint needs the complete sequencer ledger", ErrUnsupported)
	}
	ends, err := c.checkpointSources(m)
	if err != nil {
		return err
	}
	if err := ends.checkArchives(in); err != nil {
		return err
	}
	return c.checkpointSlots(m, ends)
}
