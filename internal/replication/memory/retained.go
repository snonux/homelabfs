package memory

import (
	"bytes"
	"cmp"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Retained is what M holds of one obligation whose choice it accepted: the origin's
// frames and M's answers to them. Result is nil until M accepted it.
type Retained struct {
	Grant                    record.NormalRef
	Slot                     record.OrderedSlot
	Fragment, Choice, Result []byte
	Accepted                 []Acceptance // PREPARED, CHOICE and, with Result, RESULT
}

// Retained lists every obligation whose choice this M accepted, by slot. It is M's part of
// the origin's journal for a recovery: A selects nothing that M has not accepted, so a slot
// without an accepted choice is none that anybody was answered for.
func (r *Recipient) Retained() []Retained {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Retained
	for ref, h := range r.held {
		if h.phase < ChoiceAccepted {
			continue
		}
		x := Retained{Grant: ref, Slot: h.grant.Slot, Fragment: bytes.Clone(h.fragment), Choice: bytes.Clone(h.choice)}
		if h.phase == ResultAccepted {
			x.Result = bytes.Clone(h.result)
		}
		for _, a := range h.accepted {
			x.Accepted = append(x.Accepted, Acceptance{a.Ref, bytes.Clone(a.Frame)})
		}
		out = append(out, x)
	}
	slices.SortFunc(out, func(a, b Retained) int { return cmp.Compare(a.Slot.Serial, b.Slot.Serial) })
	return out
}

// RetainedLengths gives the length of each frame that Retained lists, but for the acceptances, and copies none.
func (r *Recipient) RetainedLengths(frame func(int)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, h := range r.held {
		if h.phase < ChoiceAccepted {
			continue
		}
		frame(len(h.fragment))
		frame(len(h.choice))
		if h.phase == ResultAccepted {
			frame(len(h.result))
		}
	}
}
