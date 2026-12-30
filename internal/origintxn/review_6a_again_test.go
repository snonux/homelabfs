package origintxn

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Second look at r15 slice 6a: the fixes.

// More frames for the last slot of the prefix, each at the end of a stream that the place takes in.
func TestReview6aAgainMoreFramesOfTheLastSlot(t *testing.T) {
	type world struct {
		in     RecoverInput
		p      Prefix
		result record.NormalRecord
		cert   record.NormalRecord
	}
	// add appends a frame at the end of the node's stream as the place cuts it.
	add := func(t *testing.T, w *world, node record.UUID, r record.NormalRecord) record.NormalRef {
		for i, s := range w.p.Sources {
			if s.Stream.Origin != node || s.Stream.Volume != r.Stream.Volume {
				continue
			}
			r.Stream, r.Sequence = s.Stream, s.Through+1
			raw, err := record.EncodeNormal(r)
			if err != nil {
				t.Fatal(err)
			}
			ref, _ := record.NormalReference(raw)
			w.p.Sources[i].Through, w.p.Sources[i].Last = r.Sequence, &ref
			at := slices.IndexFunc(w.in.Journals, func(j Journal) bool { return j.Node == node })
			w.in.Journals[at].Frames = slices.DeleteFunc(w.in.Journals[at].Frames, func(old []byte) bool {
				x, _ := record.NormalReference(old)
				return x.Stream == s.Stream && x.Sequence > s.Through
			})
			w.in.Journals[at].Frames = append(w.in.Journals[at].Frames, raw)
			return ref
		}
		t.Fatal("no stream")
		return record.NormalRef{}
	}
	for name, x := range map[string]struct {
		taken bool
		edit  func(*testing.T, *world)
	}{
		"as it is": {true, func(*testing.T, *world) {}},
		"a second result of the same certificate": {true, func(t *testing.T, w *world) {
			add(t, w, w.result.Stream.Origin, w.result)
		}},
		"a second result, of a later launch of the origin": {true, func(t *testing.T, w *world) {
			r := w.result
			r.Creator.Incarnation[5]++
			add(t, w, r.Stream.Origin, r)
		}},
		"a second certificate, the same": {true, func(t *testing.T, w *world) {
			add(t, w, w.cert.Stream.Origin, w.cert)
		}},
		"a second certificate, another outcome": {false, func(t *testing.T, w *world) {
			s := w.cert.Payload.(record.SlotSelection)
			s.Outcome = 3 - s.Outcome
			w.cert.Payload = s
			add(t, w, w.cert.Stream.Origin, w.cert)
		}},
		"the only result is another node's": {false, func(t *testing.T, w *world) {
			own := w.result.Stream.Origin
			for i, s := range w.p.Sources { // the origin's own is cut off
				if s.Stream == w.result.Stream {
					for _, j := range w.in.Journals {
						for _, raw := range j.Frames {
							if ref, _ := record.NormalReference(raw); ref.Stream == s.Stream && ref.Sequence == w.result.Sequence-1 {
								w.p.Sources[i].Through, w.p.Sources[i].Last = ref.Sequence, &ref
							}
						}
					}
				}
			}
			for _, l := range []record.Launch{w.in.Successor.OwnerPartner, w.in.Successor.Sequencer} {
				if l.Node != own {
					r := w.result
					r.Creator = l
					add(t, w, l.Node, r)
					return
				}
			}
		}},
		// No recovered fact has the value, and the capture holds it against the grant (VerifyJournalTxnGraph).
		"the value of the result is not that of the choice": {true, func(t *testing.T, w *world) {
			v := w.result.Payload.(record.NormalResult)
			v.Value.Code++
			review6aEdit(t, &w.in, &w.p, review6aResult(t, w.in, w.p.Cut), func(r *record.NormalRecord) { r.Payload = v })
		}},
	} {
		in, p, _ := runningPrefix(t)
		p.Sources = slices.Clone(p.Sources)
		w := world{in: in, p: p}
		for _, j := range in.Journals {
			for _, raw := range j.Frames {
				r, err := record.DecodeNormal(raw)
				if err != nil {
					t.Fatal(err)
				}
				if s, ok := r.Payload.(record.SlotSelection); ok && s.Slot == p.Cut.Slot {
					w.cert = r
				}
				if s, ok := r.Payload.(record.NormalResult); ok && s.Selected == p.Cut {
					w.result = r
				}
			}
		}
		x.edit(t, &w)
		if _, err := RecoverPrefix(w.in, w.p); (err == nil) != x.taken {
			t.Errorf("%s: %v", name, err)
		} else {
			t.Logf("%s: %v", name, err)
		}
	}
}
