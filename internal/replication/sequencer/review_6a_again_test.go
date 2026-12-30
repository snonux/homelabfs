package sequencer_test

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// Second look at r15 slice 6a: the fixes.

// Every place of an authority that began with a handoff, whose Machine imported the slots before
// it, and of the one before: over refuses none that a recovery there finds whole.
func TestReview6aAgainBehindAHandoff(t *testing.T) {
	h := newHandover(t, true, inA, inA)
	h.take(h.accept)
	h.moreWork(20)
	w, same := h.w, 0
	w.crash(w.node(w.authority.Sequencer))
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, _ *origintxn.Recovered) error {
		for at := range in.Predecessors {
			kinds := review5fKinds(t, in, at)
			for k := uint64(1); kinds[k] != 0; k++ {
				p, ok := review6aPlace(t, in, at, k)
				if !ok {
					continue
				}
				died, errD := origintxn.Recover(review6aDied(t, w, in, at, p))
				open := errD == nil && slices.ContainsFunc(died.Transactions(), func(x origintxn.RecoveredTransaction) bool { return x.Outcome == nil })
				got, err := origintxn.RecoverPrefix(runningEvidence(t, in, at), p)
				if err != nil && errD == nil && !open {
					t.Logf("authority %d slot %d kind %d, next %d: %v", at, k, kinds[k], kinds[k+1], err)
				} else if err == nil {
					same++
					review6aSame(t, "", p, got, died)
				}
			}
		}
		return nil
	}
	if err := w.takeover(inA, inB); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d the same", same)
}

// Item 2: behind a start a prefix gives the history and the effects, and no facts but those of a
// start inside its authority (6b).
func TestReview6aAgainTheFactsBehindAStart(t *testing.T) {
	w := review5fWorld(t, review5fFirst)
	var start *origintxn.Start
	w.crash(w.node(w.authority.Sequencer))
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, r *origintxn.Recovered) error {
		e, ok := w.capturedEnd(in, r)
		if !ok {
			t.Fatal("no end")
		}
		var err error
		start, err = w.startable(e, in, r)
		return err
	}
	if err := w.takeover(inC, inB); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.write(w.nodes[inO2])
	w.settle()
	w.review5fEnds(inA, func(in origintxn.RecoverInput, _ *origintxn.Recovered) {
		var p origintxn.Prefix
		for k := uint64(1); ; k++ {
			q, ok := review6aPlace(t, in, 1, k)
			if !ok {
				break
			}
			p = q
		}
		r, err := origintxn.RecoverPrefix(runningEvidence(t, w.startedAt(in, 0, start), 1), p)
		if err != nil {
			t.Fatal(err)
		}
		s, err := r.StartFacts(p.Cut, startImages)
		if m := r.CheckpointFacts(p.Cut); m.Version != 0 || err != nil || s.Version != 3 {
			t.Errorf("a prefix behind a start gives facts that a capture takes (version %d), or no start inside its authority (version %d): %v", m.Version, s.Version, err)
		}
	})
}

// Item 6, 6b: a place may honestly leave A's acceptance of the last result behind its cut, so a
// start inside an authority must not refuse such a frame.
func TestReview6aAgainAnAcceptanceBehindTheCut(t *testing.T) {
	w := review5fWorld(t, review5fFirst)
	w.write(w.nodes[inO2])
	w.settle()
	w.review5fEnds(inC, func(in origintxn.RecoverInput, _ *origintxn.Recovered) {
		k := uint64(len(review5fKinds(t, in, 0)))
		p, ok := review6aPlace(t, in, 0, k)
		if !ok {
			t.Fatal("no place")
		}
		a := in.Predecessors[0].Sequencer.Node
		for i, s := range p.Sources {
			if s.Stream.Origin != a || s.Last == nil || s.Last.Kind != record.NormalAcceptanceKind {
				continue
			}
			for _, j := range in.Journals {
				for _, raw := range j.Frames {
					if ref, _ := record.NormalReference(raw); j.Node == a && ref.Stream == s.Stream && ref.Sequence == s.Through-1 {
						p.Sources[i].Through, p.Sources[i].Last = ref.Sequence, &ref
					}
				}
			}
			slot := record.OrderedSlot{}
			for _, j := range in.Journals {
				for _, raw := range j.Frames {
					if ref, _ := record.NormalReference(raw); ref == *s.Last {
						slot, _ = review5fSlot(t, raw)
					}
				}
			}
			_, err := origintxn.RecoverPrefix(runningEvidence(t, in, 0), p)
			t.Logf("K is %d, the acceptance behind the cut is of slot %d: %v", k, slot.Serial, err)
			if err != nil || slot.Serial > k {
				t.Errorf("the place without the acceptance of slot %d, K is %d: %v", slot.Serial, k, err)
			}
		}
	})
}
