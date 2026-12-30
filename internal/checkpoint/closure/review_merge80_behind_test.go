package closure

import (
	"maps"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of the merge of PR 79 into PR 80: the index behind a start (behind.go) keeps the seal and
// the fragment that stagedByRight asks for, and it still needs both. No capture gets that far, since the
// typed graph refuses a seal; so this looks at the slots alone.
func TestReviewMerge80AStagedSlotBehindAStart(t *testing.T) {
	_, m, frames := capturedTwoSlots(t)
	one, s := m.Slots[0], m.Slots[1]
	k := m.Cut.Slot
	k.Serial = one.Serial
	pred := m
	pred.Cut, pred.Slots = record.SelectedRef{Slot: k, Certificate: one.Selection}, m.Slots[:1]
	digest, err := record.ClosureCheckpointDigest(pred)
	if err != nil {
		t.Fatal(err)
	}
	// The start's cuts: right before the grant of the second slot, and its origin has nothing yet.
	start := record.MixedClosureCheckpoint{Manifest: pred}
	start.Manifest.Sources = nil
	for _, x := range m.Sources {
		switch x.Stream {
		case s.Grant.Stream:
			x.Through = s.Grant.Sequence - 1
		case s.Fragment.Stream:
			x.Through = s.Fragment.Sequence - 1
		}
		x.Last = nil
		for ref := range frames {
			if ref.Stream == x.Stream && ref.Sequence == x.Through {
				x.Last = &ref
			}
		}
		start.Manifest.Sources = append(start.Manifest.Sources, x)
	}

	next := record.Launch{Node: s.Fragment.Creator.Node, Incarnation: id(0x77)}
	fragment := fork(t, frames, s.Fragment, func(r *record.NormalRecord) { r.Creator = next })
	choice := fork(t, frames, s.Choice, func(r *record.NormalRecord) {
		p := r.Payload.(record.OriginChoice)
		p.Choice, p.Prepared, p.Fragment = 2, nil, []record.NormalRef{fragment}
		r.Creator, r.Payload = next, p
	})
	selection := fork(t, frames, s.Selection, func(r *record.NormalRecord) {
		p := r.Payload.(record.SlotSelection)
		p.Choice, p.Outcome = choice, 2
		r.Payload = p
	})
	g, err := record.DecodeNormal(frames[s.Grant])
	if err != nil {
		t.Fatal(err)
	}
	sealed := func(at uint64, grant record.NormalRef) (record.NormalRef, []byte) {
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: s.Grant.Stream, Sequence: at, Operation: g.Operation, Creator: s.Grant.Creator, Observed: g.Observed,
			Payload: record.LifetimeSeal{Authority: k.Authority, Old: s.Fragment.Creator, Successor: next, Attempt: id(0x7b), State: 2,
				IssuedThrough: s.Serial, Grants: []record.NormalRef{grant}, Unresolved: []record.NormalRef{grant}, Exclusion: record.Hash{1}}})
		if err != nil {
			t.Fatal(err)
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		return ref, raw
	}
	seal, sealRaw := sealed(s.Selection.Sequence+1, s.Grant)

	want := m
	want.Cut.Certificate, want.Predecessor = selection, &digest
	look := func(change func(map[record.NormalRef][]byte, *record.MixedClosureCheckpoint)) error {
		x, from := maps.Clone(frames), start
		from.Manifest.Sources = append([]record.SourceCut(nil), start.Manifest.Sources...)
		x[seal] = sealRaw
		for _, ref := range []record.NormalRef{s.Fragment, s.Choice, s.Selection, *s.Result} {
			delete(x, ref)
		}
		if change != nil {
			change(x, &from)
		}
		ix := &index{frames: map[record.NormalRef][]byte{}, selections: map[record.NormalRef]record.SlotSelection{}, grants: map[record.NormalRef]record.NormalGrant{},
			phases: map[record.NormalRef]record.TxnSlot{}, choices: map[record.NormalRef]record.OriginChoice{}, results: map[record.NormalRef]record.NormalRef{}}
		for ref, raw := range x {
			// What the trim took: all below the cuts but the frame at each.
			below := false
			for _, c := range from.Manifest.Sources {
				below = below || c.Stream == ref.Stream && (ref.Sequence < c.Through || ref.Sequence == c.Through && c.Last != nil && *c.Last != ref)
			}
			if below {
				continue
			}
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			ix.frames[ref] = raw
			ix.add(ref, r.Payload)
		}
		if err := ix.behind(from); err != nil {
			return err
		}
		if len(ix.selections) != 1 {
			t.Fatalf("%d certificates behind the start", len(ix.selections))
		}
		c := want
		if c.Slots, err = ix.chain(c, ordinary(&pred)); err != nil {
			return err
		}
		if len(c.Slots) != 1 || c.Slots[0].Fragment != fragment {
			t.Fatalf("slots %+v", c.Slots)
		}
		return verifyFrames(c, ix.frames, ordinary(&pred))
	}
	if err := look(nil); err != nil {
		t.Fatalf("a slot declined under A's seal, both behind the start: %v", err)
	}
	for name, change := range map[string]func(map[record.NormalRef][]byte, *record.MixedClosureCheckpoint){
		"no seal": func(x map[record.NormalRef][]byte, _ *record.MixedClosureCheckpoint) { delete(x, seal) },
		"a seal of another grant": func(x map[record.NormalRef][]byte, _ *record.MixedClosureCheckpoint) {
			delete(x, seal)
			ref, raw := sealed(s.Selection.Sequence+1, one.Grant)
			x[ref] = raw
		},
		"the seal is the frame at the cut": func(_ map[record.NormalRef][]byte, from *record.MixedClosureCheckpoint) {
			for i := range from.Manifest.Sources {
				if from.Manifest.Sources[i].Stream == seal.Stream {
					from.Manifest.Sources[i].Through, from.Manifest.Sources[i].Last = seal.Sequence, &seal
				}
			}
		},
		"no fragment": func(x map[record.NormalRef][]byte, _ *record.MixedClosureCheckpoint) { delete(x, fragment) },
	} {
		if err := look(change); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}
