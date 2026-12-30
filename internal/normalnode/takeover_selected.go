package normalnode

// The certificate that the promise of a takeover names (takeover.CloseConfig.Selected; task ad5, T12;
// docs/spec/Takeover/19-the-successor.md, "The certificate that the promise names"). It is read from this node's copies of A's
// journals: the survey has the frames of the two nodes of the pair alone, and what A kept for itself is not among them.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// TakeoverSelected gives the selection certificate of the highest slot of volume that is in a durable, verified copy of a journal
// of the sequencer at this node, and false if there is none.
func (n *Node) TakeoverSelected(ctx context.Context, a record.NormalAuthority, volume record.UUID) (ref record.NormalRef, ok bool, err error) {
	c := n.catchUp.Load()
	if c == nil {
		return ref, false, errors.New("normalnode: this node keeps no copies")
	}
	if len(a.Volumes) != 1 || a.Volumes[0].Volume != volume {
		return ref, false, fmt.Errorf("normalnode: volume %s is not the one of the authority", volume)
	}
	if a.Sequencer.Node == c.self.Node {
		return ref, false, errors.New("normalnode: this node is the sequencer, so it has no copy of its own journal")
	}
	before, still := c.still()
	if !still {
		return c.selectedInRound(ctx, a)
	}
	ref, ok, err = c.selectedUnopened(ctx, a)
	if now, still := c.still(); !still || now != before {
		return record.NormalRef{}, false, errLookedBeside
	}
	return ref, ok, err
}

func (c *CatchUp) selectedInRound(ctx context.Context, a record.NormalAuthority) (best record.NormalRef, ok bool, err error) {
	c.mu.RLock()
	r := c.round
	c.mu.RUnlock()
	switch {
	case r == nil || r.receiver == nil:
		return best, false, errors.New("normalnode: the copies are not open yet")
	case !c.isRoundOf(r, a):
		return best, false, errOtherRound
	}
	var copies []*segment.OriginSource
	for _, s := range r.receiver.Copies() {
		if s.Origin != a.Sequencer.Node {
			continue
		}
		src, err := r.receiver.Copy(s)
		if err != nil {
			return best, false, err
		}
		copies = append(copies, src)
	}
	best, ok, err = lastSelected(ctx, copies)
	if !c.isRoundOf(r, a) {
		return record.NormalRef{}, false, errOtherRound
	}
	return best, ok, err
}

// selectedUnopened is for a node that was started again behind its answer to D3: nobody opened the copies, so this syncs what an
// earlier launch can have left, as the promise names a frame that is durable.
func (c *CatchUp) selectedUnopened(ctx context.Context, a record.NormalAuthority) (best record.NormalRef, ok bool, err error) {
	all, err := receiver.LookAtCopies(ctx, c.journals.backend, a, c.self.Node, c.journals.limits, &segment.OriginLooks{})
	if err != nil {
		return best, false, err
	}
	var copies []*segment.OriginSource
	for _, l := range all {
		if l.Stream.Origin != a.Sequencer.Node {
			continue
		}
		if l.Err != nil {
			return best, false, fmt.Errorf("normalnode: the copy of journal %s: %w", l.Stream.Journal, l.Err)
		}
		if err := segment.SyncDirectory(ctx, c.journals.backend, receiver.CopyDirectory(l.Stream)); err != nil {
			return best, false, err
		}
		copies = append(copies, l.Source)
	}
	return lastSelected(ctx, copies)
}

// lastSelected reads each copy from its end to the first certificate: a journal has its slots in their order.
func lastSelected(ctx context.Context, copies []*segment.OriginSource) (best record.NormalRef, ok bool, err error) {
	var serial uint64
	for _, src := range slices.DeleteFunc(copies, func(s *segment.OriginSource) bool { return s == nil }) {
		_, err := src.EachBack(ctx, func(raw []byte, ref record.NormalRef) (more bool, err error) {
			if ref.Kind != record.NormalSelectionKind {
				return true, nil
			}
			f, err := record.DecodeNormal(raw)
			if err != nil {
				return false, err
			}
			slot, named, err := slotOf(f.Payload)
			if err != nil || !named {
				return false, errors.Join(err, fmt.Errorf("normalnode: certificate %s names no slot", ref.Stream.Journal))
			}
			if !ok || slot.Serial > serial {
				best, serial, ok = ref, slot.Serial, true
			}
			return false, nil
		})
		if err != nil {
			return record.NormalRef{}, false, err
		}
	}
	return best, ok, nil
}
