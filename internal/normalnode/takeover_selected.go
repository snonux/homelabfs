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
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// TakeoverSelected gives the selection certificate of the highest slot of volume that is in a durable, verified copy of a journal
// of the sequencer at this node, or in the journal itself if this node is the sequencer (selectedHere), and false if there is none. Under a successor without a slot, whose base this node has, it is the first
// frame of an own journal instead (openedUnder).
func (n *Node) TakeoverSelected(ctx context.Context, a record.NormalAuthority, volume, lost record.UUID) (ref record.NormalRef, ok bool, err error) {
	c := n.catchUp.Load()
	if c == nil {
		return ref, false, errors.New("normalnode: this node keeps no copies")
	}
	if len(a.Volumes) != 1 || a.Volumes[0].Volume != volume {
		return ref, false, fmt.Errorf("normalnode: volume %s is not the one of the authority", volume)
	}
	defer func() {
		if err == nil && !ok && n.beganWith(a) {
			ref, ok, err = c.openedUnder(ctx, a)
		}
	}()
	if a.Sequencer.Node == c.self.Node {
		return n.selectedHere(ctx, a, lost)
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

// beganWith: a takeover made a, and this node knows what a began with, with a slot of the authorities before.
func (n *Node) beganWith(a record.NormalAuthority) bool {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil || takeover.First(a) || n.repl == nil {
		return false
	}
	k := n.repl.roles.succeeds(hash)
	return k.began()
}

// openedUnder is for a successor under which no slot was selected yet, as behind an end between the commit and the first write. The promise
// has to name a frame, and it proves nothing by it (P1e). The last certificate of the authority before is in no journal of this epoch, and
// may be on no disk at all. The first frame of an own journal is in the survey for sure.
func (c *CatchUp) openedUnder(ctx context.Context, a record.NormalAuthority) (ref record.NormalRef, ok bool, err error) {
	own, err := c.lookAtOwn(ctx, a, &segment.OriginLooks{})
	if err != nil {
		return ref, false, err
	}
	for _, s := range own {
		if s.err != nil || s.src == nil {
			return record.NormalRef{}, false, errors.Join(fmt.Errorf("normalnode: the own journal %s cannot be read", s.stream.Journal), s.err)
		}
		if last, err := s.src.LastFrame(ctx); err != nil {
			return record.NormalRef{}, false, err
		} else if last == nil { // its launch ended, or had no room, before the first frame; or a trim took all
			continue
		}
		_, err := s.src.EachBackIn(ctx, 1, 1, func(_ []byte, at record.NormalRef) (bool, error) {
			if !ok && at.Kind == record.NormalOpen {
				ref, ok = at, true
			}
			return false, nil
		})
		if err != nil {
			return record.NormalRef{}, false, err
		}
	}
	return ref, ok, nil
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

func lastSelected(ctx context.Context, copies []*segment.OriginSource) (best record.NormalRef, ok bool, err error) {
	best, _, ok, err = lastSelection(ctx, copies)
	return best, ok, err
}

// lastSelection reads each copy from its end to the first certificate: a journal has its slots in their order. choice is what it selected.
func lastSelection(ctx context.Context, copies []*segment.OriginSource) (best, choice record.NormalRef, ok bool, err error) {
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
				best, serial, ok, choice = ref, slot.Serial, true, record.NormalRef{}
				if s, is := f.Payload.(record.SlotSelection); is {
					choice = s.Choice
				}
			}
			return false, nil
		})
		if err != nil {
			return record.NormalRef{}, record.NormalRef{}, false, err
		}
	}
	return best, choice, ok, nil
}
