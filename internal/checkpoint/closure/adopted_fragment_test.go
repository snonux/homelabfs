package closure

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// A slot that the next launch of its origin staged and declined is taken with A's seal as
// proof, and only with that (Takeover part 2, stage-then-DECLINE).
func TestVerifyFramesTakesASealedDecline(t *testing.T) {
	type world struct {
		seal     record.LifetimeSeal
		sequence uint64
		creator  record.Launch
		choice   record.OriginChoice
		chooser  record.Launch
	}
	for name, tc := range map[string]struct {
		change func(w *world, grant, selection record.NormalRef)
		want   bool
	}{
		"as it is":                   {func(*world, record.NormalRef, record.NormalRef) {}, true},
		"no such grant in the seal":  {func(w *world, _, _ record.NormalRef) { w.seal.Grants, w.seal.Unresolved, w.seal.State = nil, nil, 1 }, false},
		"its choice was found":       {func(w *world, _, _ record.NormalRef) { w.seal.Unresolved = nil }, false},
		"for another launch":         {func(w *world, _, _ record.NormalRef) { w.seal.Successor.Incarnation = id(0x78) }, false},
		"of another launch":          {func(w *world, _, _ record.NormalRef) { w.seal.Old.Incarnation = id(0x79) }, false},
		"another authority":          {func(w *world, _, _ record.NormalRef) { w.seal.Authority[0]++ }, false},
		"not by A":                   {func(w *world, _, _ record.NormalRef) { w.creator.Incarnation = id(0x7a) }, false},
		"before the grant":           {func(w *world, g, _ record.NormalRef) { w.sequence = g.Sequence - 1 }, false},
		"after the selection":        {func(w *world, _, s record.NormalRef) { w.sequence = s.Sequence + 1 }, false},
		"a COMMIT":                   {func(w *world, _, _ record.NormalRef) { w.choice.Choice = 1 }, false},
		"a choice of the old launch": {func(w *world, _, _ record.NormalRef) { w.chooser = w.seal.Old }, false},
	} {
		t.Run(name, func(t *testing.T) {
			_, m, frames := capturedTwoSlots(t)
			s := &m.Slots[1]
			g, err := record.DecodeNormal(frames[s.Grant])
			if err != nil {
				t.Fatal(err)
			}
			c, err := record.DecodeNormal(frames[s.Choice])
			if err != nil {
				t.Fatal(err)
			}
			next := record.Launch{Node: s.Fragment.Creator.Node, Incarnation: id(0x77)}
			fragment := fork(t, frames, s.Fragment, func(r *record.NormalRecord) { r.Creator = next })
			w := world{creator: s.Grant.Creator, sequence: s.Selection.Sequence + 1, choice: c.Payload.(record.OriginChoice), chooser: next,
				seal: record.LifetimeSeal{Authority: m.Cut.Slot.Authority, Old: s.Fragment.Creator, Successor: next, Attempt: id(0x7b), State: 2,
					IssuedThrough: s.Serial, Grants: []record.NormalRef{s.Grant}, Unresolved: []record.NormalRef{s.Grant}, Exclusion: record.Hash{1}}}
			prepared := w.choice.Prepared
			w.choice.Choice, w.choice.Fragment = 2, []record.NormalRef{fragment}
			selected := s.Selection
			selected.Sequence += 1000
			tc.change(&w, s.Grant, selected)
			if w.choice.Choice == 2 {
				prepared = nil
			}
			w.choice.Prepared = prepared
			raw, err := record.EncodeNormal(record.NormalRecord{Stream: s.Grant.Stream, Sequence: w.sequence, Operation: g.Operation, Creator: w.creator, Observed: g.Observed, Payload: w.seal})
			if err != nil {
				t.Fatal(err)
			}
			ref, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			frames[ref] = raw
			choice := fork(t, frames, s.Choice, func(r *record.NormalRecord) { r.Creator, r.Payload = w.chooser, w.choice })
			selection := fork(t, frames, s.Selection, func(r *record.NormalRecord) {
				p := r.Payload.(record.SlotSelection)
				p.Choice, p.Outcome = choice, w.choice.Choice
				r.Payload = p
			})
			s.Fragment, s.Choice, s.Selection, s.Result = fragment, choice, selection, nil
			if err := VerifyFrames(m, frames, nil); (err == nil) != tc.want {
				t.Fatalf("taken %v, want %v: %v", err == nil, tc.want, err)
			}
			if delete(frames, ref); VerifyFrames(m, frames, nil) == nil {
				t.Fatal("taken without a seal")
			}
		})
	}
}
