package sequencer_test

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// Independent review of r15 slice 6a: what the capture says at the places that the prefix takes.
func TestReview6aTheCaptureAtEachPlace(t *testing.T) {
	review6aHistory(t, 1, 2, func(w *crashWorld, in origintxn.RecoverInput) {
		for at := range in.Predecessors {
			kinds := review5fKinds(t, in, at)
			running := runningEvidence(t, in, at)
			for k := uint64(1); kinds[k] != 0; k++ {
				p, ok := review6aPlace(t, in, at, k)
				if !ok {
					continue
				}
				got, err := origintxn.RecoverPrefix(running, p)
				if err != nil {
					continue
				}
				v := w.view(in.Predecessors[at], p.Cut)
				for i := range v.Streams {
					n := slices.IndexFunc(p.Sources, func(s record.SourceCut) bool { return s.Stream == v.Streams[i].Stream })
					v.Streams[i].Frames = v.Streams[i].Frames[:p.Sources[n].Through]
				}
				if _, err := closure.CaptureMixed(v, mixedMeta(), got.CheckpointFacts(p.Cut)); err != nil {
					t.Logf("authority %d slot %d kind %d (next %d): the prefix is taken, the capture is not: %v", at, k, kinds[k], kinds[k+1], err)
				}
			}
		}
	})
}

// A node without a slot, but with a frame of its own, whose journal is not handed in and that no
// source names. Text, item 2: "What it refuses: a stream that is left out".
func TestReview6aAJournalWithFramesIsLeftOut(t *testing.T) {
	w := review5fWorld(t, review5fFirst)
	w.crash(w.node(w.authority.Sequencer))
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, _ *origintxn.Recovered) error {
		c := w.nodes[inC].launch
		stream := streamUnder(in.Predecessors[0], c.Node, volume)
		var a record.MemoryAcceptance // as A wrote one, with C for its holder: it names no slot that is decided by it
		frames, slots := 0, map[uint64]bool{}
		for _, j := range in.Journals {
			for _, raw := range j.Frames {
				f, err := record.DecodeNormal(raw)
				if err != nil {
					t.Fatal(err)
				}
				frames++
				if x, ok := f.Payload.(record.MemoryAcceptance); ok {
					a = x
				}
				if x, ok := f.Payload.(record.SlotSelection); ok {
					slots[x.Slot.Serial] = true
				}
			}
		}
		t.Logf("%d frames for %d slots", frames, len(slots))
		a.Recipient = c
		_, raw := w.f.encode(stream, c, 1, uid(0x99), a)
		var p origintxn.Prefix
		for k := uint64(1); ; k++ {
			q, ok := review6aPlace(t, in, 0, k)
			if !ok {
				break
			}
			p = q
		}
		p.Sources = slices.DeleteFunc(p.Sources, func(s record.SourceCut) bool { return s.Stream.Origin == c.Node })
		less := runningEvidence(t, in, 0)
		less.Journals = slices.DeleteFunc(slices.Clone(less.Journals), func(j origintxn.Journal) bool { return j.Node == c.Node })
		_, without := origintxn.RecoverPrefix(less, p)
		less.Journals = append(less.Journals, origintxn.Journal{Node: c.Node, Frames: [][]byte{raw}})
		_, with := origintxn.RecoverPrefix(less, p)
		t.Logf("with the journal: %v; without: %v", with, without)
		if with == nil || without == nil {
			t.Error("a node that is left out is taken")
		}
		return nil
	}
	if err := w.takeover(inC, inB); err != nil {
		t.Fatal(err)
	}
}

// Part 12, item 5, names 4096 slots as the bound of one checkpoint. The capture verifies the graph
// of all frames of its view (closure.CaptureMixed, record.VerifyJournalTxnGraph), and that has 4096
// nodes. This says how many slots those are.
func TestReview6aHowManySlotsACaptureHolds(t *testing.T) {
	w := review5fWorld(t, review5fFirst)
	for n := uint64(2); n < 20; n++ {
		w.rename(w.nodes[inO1], n)
		w.settle()
	}
	w.crash(w.node(w.authority.Sequencer))
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, _ *origintxn.Recovered) error {
		slots, frames := len(review5fKinds(t, in, 0)), 0
		for _, j := range in.Journals {
			frames += len(j.Frames)
		}
		t.Logf("%d slots have %d frames: 4096 frames are %d slots", slots, frames, 4096*slots/frames)
		return nil
	}
	if err := w.takeover(inC, inB); err != nil {
		t.Fatal(err)
	}
}

// An authority died with a grant that nobody chose. The evidence of one node has it, that of
// another node lacks it (A's disk came back older, or it was never handed on). Both prefixes of the
// next authority are taken, with one history digest, and yet the facts are not the same. So the
// nodes need one agreed set of that evidence (part 12, item 4).
func TestReview6aTwoNodesWithOtherEvidenceOfTheAuthorityBefore(t *testing.T) {
	w := review5fWorld(t, review5fFirst)
	a := w.authority
	w.write(w.nodes[inO2])
	if e, err := w.machine.Step(t.Context()); err != nil || e.Kind != sequencer.Granted {
		t.Fatalf("%+v %v", e, err)
	}
	granted := w.machine.Last().Slot.Serial + 1
	w.review5fEnds(inC, nil)
	w.settle()
	w.write(w.nodes[inO2])
	w.settle()
	w.review5fEnds(inA, func(in origintxn.RecoverInput, _ *origintxn.Recovered) {
		running := runningEvidence(t, in, 1)
		var p origintxn.Prefix
		for k := uint64(1); ; k++ {
			q, ok := review6aPlace(t, in, 1, k)
			if !ok {
				break
			}
			p = q
		}
		one, err := origintxn.RecoverPrefix(running, p)
		if err != nil {
			t.Fatal(err)
		}
		older := running
		older.Journals, older.Witnesses = slices.Clone(running.Journals), nil
		for i, j := range older.Journals {
			older.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
				s, ok := review5fSlot(t, raw)
				ref, _ := record.NormalReference(raw)
				return ok && s.Serial >= granted && ref.Stream.Epoch == a.Volumes[0].Epoch
			})
			x, _ := w.witness(a, j.Node, older.Journals[i].Frames)
			older.Witnesses = append(older.Witnesses, x)
		}
		two, err := origintxn.RecoverPrefix(older, p)
		if err != nil {
			t.Fatal(err)
		}
		x, y := one.CheckpointFacts(p.Cut), two.CheckpointFacts(p.Cut)
		if x.History != y.History || slices.Equal(x.Highest, y.Highest) {
			t.Errorf("part 12, item 4, says that these differ in the highest serials alone: %v, %v", x, y)
		}
	})
}
