package origintxn

import (
	"fmt"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// What the engine forgets below a slot where every node of the authority has a start
// (docs/spec/Transactions/15-memory-below-a-start.md, item 6): no recovery reads a frame from
// below it. The slot itself stays, for the next one names it, and a slot before it is over at
// A, as A grants none before the last one is protected.

// endedSlot is one phase slot that is over, with every frame that A has of it.
type endedSlot struct {
	serial uint64
	grant  record.NormalRef
	refs   []record.NormalRef
}

// retain keeps a frame of the outstanding slot.
func (s *Sequencer) retain(ref record.NormalRef, raw []byte) {
	s.frames[ref] = raw
	if s.cur != nil && !slices.Contains(s.cur.refs, ref) {
		s.cur.refs = append(s.cur.refs, ref)
	}
}

// Forget lets go of the phase slots before the one with serial below. These stay: the slots of
// the open sessions and of the affinity, whose whole exchange each later transaction shows
// again; the grants that a later record will name; and each frame that a slot which stays names.
// Below must not lie inside a transaction. If it does, nothing goes.
//
// A verifier that has not come to below yet cannot walk there afterwards, so the caller has it
// prove the slots up to below first (logicalview.Descender).
func (s *Sequencer) Forget(below uint64) error {
	if s.cur != nil && s.serial < below {
		return fmt.Errorf("origintxn: slot %d is not over: %w", s.serial, ErrRole)
	}
	whole, single := map[record.NormalRef]bool{}, map[record.NormalRef]bool{}
	for id, ref := range s.sessions {
		if r := s.retired[id]; r == nil || !r.closed {
			whole[ref] = true
			if r != nil && r.latest != nil {
				single[r.latest.ref] = true
			}
		}
	}
	for _, ref := range s.affinity {
		whole[ref] = true
	}
	for _, t := range s.txns {
		if t.result != nil {
			single[t.result.ref] = true // the next floor names it (terminals)
		} else if t.claim != nil && t.claim.selected.Slot.Serial < below {
			return fmt.Errorf("origintxn: slot %d is inside a transaction: %w", below, ErrRole)
		}
	}
	stays := func(e endedSlot) bool { return e.serial >= below || whole[e.grant] }
	kept := slices.Clone(s.ended)
	if s.cur != nil {
		kept = append(kept, endedSlot{serial: s.serial, grant: s.cur.grant.ref, refs: s.cur.refs})
	}
	for _, e := range kept {
		if stays(e) {
			if err := s.name(single, e.refs); err != nil {
				return err
			}
		}
	}
	s.ended = slices.DeleteFunc(s.ended, func(e endedSlot) bool {
		if stays(e) {
			return false
		}
		delete(s.finished, e.grant)
		delete(s.accepted, e.grant)
		return true
	})
	gone := func(ref record.NormalRef, _ []byte) bool { return !single[ref] }
	maps.DeleteFunc(s.frames, gone)
	maps.DeleteFunc(s.past, gone)
	maps.DeleteFunc(s.before, func(ref record.NormalRef, _ bool) bool { return !single[ref] })
	s.issued = slices.DeleteFunc(s.issued, func(ref record.NormalRef) bool { _, held := s.frames[ref]; return !held })
	for _, t := range s.txns {
		if t.result != nil { // an answer needs none of it
			t.plan, t.participants, t.cuts = Plan{}, nil, nil
			t.begins, t.prepares, t.installs, t.acks = nil, nil, nil, nil
		}
	}
	return nil
}

// name adds refs, and what their frames name, to out.
func (s *Sequencer) name(out map[record.NormalRef]bool, refs []record.NormalRef) error {
	for _, ref := range refs {
		out[ref] = true
		deps, err := record.NormalFrameDependencies(s.frames[ref])
		if err != nil {
			return err
		}
		for _, dep := range deps {
			out[dep] = true
		}
	}
	return nil
}

// Forget lets go of this origin's phase slots under authority before the one with serial below.
// It takes no part in one of them again: a grant that came once more would otherwise get a
// second choice.
func (o *Origin) Forget(authority record.Hash, below uint64) {
	o.below[authority] = max(o.below[authority], below)
	maps.DeleteFunc(o.slots, func(_ record.NormalRef, s *originSlot) bool {
		return s.fixed && o.forgotten(s.grant.header.Slot)
	})
	clear(o.replies)
}

func (o *Origin) forgotten(slot record.OrderedSlot) bool {
	return slot.Serial < o.below[slot.Authority]
}

// Forget lets go of the phase slots before the one with serial below. A repeat of a message for
// one of them gets no answer, as A needs none. One without its RESULT_ACCEPT stays.
func (m *Memory) Forget(below uint64) {
	m.below = max(m.below, below)
	maps.DeleteFunc(m.held, func(_ record.NormalRef, h *holding) bool {
		return h.resultAccept.raw != nil && h.grant.header.Slot.Serial < m.below
	})
}

// Slots is how many phase slots m holds.
func (m *Memory) Slots() int { return len(m.held) }

// late reports a message for a slot that m let go. It is asked about a grant that m does not hold.
func (m *Memory) late(msg Message) bool {
	if len(msg.Frames) != 2 { // a choice, or a result with its certificate
		return false
	}
	r, err := record.DecodeNormal(msg.Frames[1])
	if err != nil {
		return false
	}
	switch p := r.Payload.(type) {
	case record.OriginChoice:
		return p.Grant == msg.Grant && p.Slot.Serial < m.below
	case record.SlotSelection:
		return p.Grant == msg.Grant && p.Slot.Serial < m.below
	}
	return false
}
