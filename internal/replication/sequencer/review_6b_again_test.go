package sequencer_test

import (
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// Second look at r15 slice 6b: the fixes.

// review6bLose drops the last frames of one own journal of n under authority a.
func review6bLose(t *testing.T, d review6bDisks, a record.NormalAuthority, n, v record.UUID, drop int) review6bDisks {
	t.Helper()
	d = d.clone()
	stream := streamUnder(a, n, v)
	_, own := review6bSplit(t, d.own[n])
	from := len(own[stream]) - drop
	d.own[n] = slices.DeleteFunc(d.own[n], func(raw []byte) bool {
		ref, _ := record.NormalReference(raw)
		return ref.Stream == stream && int(ref.Sequence) > from //nolint:gosec // small
	})
	return d
}

// review6bAgainWorld is one authority: a transaction of O1, then ordinary writes of O1 and O2, and a
// second transaction. Its disks, and a start at each place.
func review6bAgainWorld(t *testing.T, see func(w *crashWorld, in origintxn.RecoverInput, disks review6bDisks, truth *origintxn.Recovered, starts []*origintxn.Start)) {
	t.Helper()
	w := review5fWorld(t, review5fFirst)
	w.write(w.nodes[inO1])
	w.settle()
	w.write(w.nodes[inO2])
	w.settle()
	w.rename(w.nodes[inO2], 2)
	w.settle()
	w.write(w.nodes[inO1])
	w.settle()
	w.review5fEnds(inC, func(in origintxn.RecoverInput, truth *origintxn.Recovered) {
		in.Equivalents = nil
		for _, a := range in.Predecessors {
			in.Gone = append(in.Gone, a.Sequencer, a.OwnerPartner)
		}
		starts := []*origintxn.Start{}
		for k := uint64(1); ; k++ {
			p, ok := review6aPlace(t, in, 0, k)
			if !ok {
				break
			}
			if s, _, err := w.startInside(runningEvidence(t, in, 0), p); err == nil {
				starts = append(starts, s)
			}
		}
		see(w, in, review6bRead(in), truth, starts)
	})
}

// One node other than A lost the ends of its journals on both volumes, below and behind the cuts.
// Whatever the recovery from the start takes is the history there was: A's disk is whole.
func TestReview6bAgainOneNodeLostItsEnds(t *testing.T) {
	review6bAgainWorld(t, func(w *crashWorld, in origintxn.RecoverInput, disks review6bDisks, truth *origintxn.Recovered, starts []*origintxn.Start) {
		tally := map[string]int{}
		a := in.Predecessors[0]
		for _, n := range []int{inO1, inO2} {
			node := w.nodes[n].launch.Node
			_, own := review6bSplit(t, disks.own[node])
			for _, one := range []int{0, 1, 2, 3, 4, 7, 11, 40} {
				for _, two := range []int{0, 1, 2, 5, 9, 40} {
					one, two := min(one, len(own[streamUnder(a, node, volume)])), min(two, len(own[streamUnder(a, node, second)]))
					d := review6bLose(t, review6bLose(t, disks, a, node, volume, one), a, node, second, two)
					for what, x := range map[string]origintxn.RecoverInput{"alone": in, "copy": w.copied(in, false, node)} {
						for _, s := range []*origintxn.Start{starts[(one+two)%len(starts)], starts[len(starts)-1-(one+3*two)%3]} {
							less, trimmed := d.trimmed(t, x, 0, s, true)
							got, err := origintxn.Recover(less.sealed(t, trimmed))
							if err != nil {
								tally[what+" refused"]++
								continue
							}
							tally[what+" taken"]++
							if diff := review6bDiffer(s, got, truth); diff != "" {
								t.Errorf("node %d lost %d and %d, %s, start at %d: %.300s", n, one, two, what, s.Checkpoint.Manifest.Cut.Slot.Serial, diff)
							}
						}
					}
				}
			}
		}
		t.Logf("%v", tally)
	})
}

// Two disks are in an older state, O's and A's, and A has no other witness. certifiable asks for
// O's disk since it alone says how far A's stream went; one that ends below the cut does not say
// it, and here the start knows that it does. The recovery must not take less than there was where
// the full replay refuses.
func TestReview6bAgainAShortDiskIsNoWitnessForA(t *testing.T) {
	review6bAgainWorld(t, func(w *crashWorld, in origintxn.RecoverInput, disks review6bDisks, truth *origintxn.Recovered, starts []*origintxn.Start) {
		a := in.Predecessors[0]
		disks.copies = nil
		tally := map[string]int{}
		cuts := func(s *origintxn.Start, stream record.OriginStream) int {
			for _, x := range s.Checkpoint.Manifest.Sources {
				if x.Stream == stream {
					return int(x.Through) //nolint:gosec // small
				}
			}
			return 0
		}
		for _, s := range starts {
			for _, n := range []int{inO1, inO2} {
				node := w.nodes[n].launch.Node
				for below := 1; below < 4; below++ {
					d := disks
					for _, v := range []record.UUID{volume, second} {
						for _, x := range []record.UUID{node, a.Sequencer.Node} { // back to the state right at the cuts
							stream := streamUnder(a, x, v)
							_, own := review6bSplit(t, d.own[x])
							drop := len(own[stream]) - cuts(s, stream)
							if x == node && v == volume {
								drop = min(drop+below, len(own[stream]))
							}
							d = review6bLose(t, d, a, x, v, drop)
						}
					}
					_, errF := origintxn.Recover(d.sealed(t, in))
					x := d.sealed(t, in)
					x.Start = s
					got, err := origintxn.Recover(x)
					key := fmt.Sprintf("full taken %t, start taken %t", errF == nil, err == nil)
					if err == nil && got.Baseline() != truth.Baseline() {
						key += ", less than there was"
						if errF != nil {
							t.Errorf("start at %d, node %d ends %d below: %d of %d writes of others; the full replay: %.200v", s.Checkpoint.Manifest.Cut.Slot.Serial, n, below, len(got.OthersWrites()), len(truth.OthersWrites()), errF)
						}
					}
					tally[key]++
				}
			}
		}
		t.Logf("%v", tally)
	})
}

// O2's disk came back in a state from before the start and went on writing under the same authority:
// the choice of the slot behind K stands at a place below the cut. A accepted it and died before its
// certificate. No frame of a later slot lies below a cut, the prefix proved that. So such a frame is a
// contradiction, or its choice counts; it must not be dropped as one of those below.
func TestReview6bAgainAChoiceOfALaterSlotBelowTheCut(t *testing.T) {
	review6bWrites(t, func(w *crashWorld, in origintxn.RecoverInput, _ *origintxn.Recovered) {
		in.Equivalents = nil
		a, o := in.Predecessors[0], w.nodes[inO2].launch.Node
		last := uint64(len(review5fKinds(t, in, 0)))
		p, _ := review6aPlace(t, in, 0, last-1)
		s, _, err := w.startInside(runningEvidence(t, in, 0), p)
		if err != nil {
			t.Fatal(err)
		}
		disks := review6bRead(in)
		disks.copies = nil
		own := disks.own[o]
		old, lately := own[:len(own)-9], own[len(own)-3:] // the last three writes have three frames each
		f, _ := record.DecodeNormal(lately[0])
		at, _ := record.NormalReference(lately[0])
		fragment, raw := w.f.encode(at.Stream, at.Creator, at.Sequence-6, f.Operation, f.Payload)
		c, _ := record.DecodeNormal(lately[1])
		choice := c.Payload.(record.OriginChoice)
		choice.Fragment = []record.NormalRef{fragment}
		_, chosen := w.f.encode(at.Stream, at.Creator, at.Sequence-5, c.Operation, choice)
		disks.own[o] = append(slices.Clone(old), raw, chosen)
		// A's stream ends behind the prepared acceptance of the last slot.
		end := uint64(0)
		for _, x := range disks.own[a.Sequencer.Node] {
			r, _ := record.DecodeNormal(x)
			if m, ok := r.Payload.(record.MemoryAcceptance); ok && m.Slot.Serial == last && m.Phase == 1 {
				end = r.Sequence
			}
		}
		disks.own[a.Sequencer.Node] = slices.DeleteFunc(slices.Clone(disks.own[a.Sequencer.Node]), func(x []byte) bool {
			ref, _ := record.NormalReference(x)
			return ref.Stream == streamUnder(a, a.Sequencer.Node, volume) && ref.Sequence > end
		})
		in.Journals = slices.Clone(in.Journals)
		for i, j := range in.Journals {
			in.Journals[i].Frames = disks.own[j.Node]
		}
		x := w.copied(in, false, o)
		_, errF := origintxn.Recover(disks.sealed(t, x))
		x.Start = s
		got, err := origintxn.Recover(disks.sealed(t, x))
		if err != nil {
			t.Logf("refused: %v", err)
		} else if len(got.OthersWrites()) == 0 {
			t.Errorf("the start inside at %d drops the durable and accepted write of slot %d without an error; the full replay: %v", last-1, last, errF)
		}
	})
}

// A copy goes out of a start as out of the full replay, byte for byte, also behind a second start.
func TestReview6bAgainWhatIsHandedOn(t *testing.T) {
	review6bAgainWorld(t, func(w *crashWorld, in origintxn.RecoverInput, disks review6bDisks, _ *origintxn.Recovered, starts []*origintxn.Start) {
		all := []record.UUID{}
		for _, j := range in.Journals {
			all = append(all, j.Node)
		}
		x := disks.sealed(t, w.copied(in, false, all...))
		for i, e := range x.Equivalents {
			x.Equivalents[i].Frames = slices.DeleteFunc(slices.Clone(e.Frames), func(raw []byte) bool {
				ref, _ := record.NormalReference(raw)
				return ref.Kind != record.NormalFragmentKind && ref.Kind != record.NormalChoiceKind
			})
		}
		full, err := origintxn.Recover(x)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range starts {
			x.Start = s
			got, err := origintxn.Recover(x)
			if err != nil {
				t.Fatal(err)
			}
			if a, b := fmt.Sprintf("%x", got.Volatile()), fmt.Sprintf("%x", full.Volatile()); len(got.Volatile()) != len(full.Volatile()) || len(a) != len(b) {
				t.Errorf("start at %d: hands on %d records, the full replay %d", s.Checkpoint.Manifest.Cut.Slot.Serial, len(got.Volatile()), len(full.Volatile()))
			}
			for i, e := range got.Volatile() {
				if e.EndsAt == nil && !slices.EqualFunc(e.Frames, full.Volatile()[i].Frames, func(a, b []byte) bool { return string(a) == string(b) }) {
					t.Errorf("start at %d: another copy of %x", s.Checkpoint.Manifest.Cut.Slot.Serial, e.Missing[14:])
				}
			}
		}
	})
}
