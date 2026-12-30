package sequencer_test

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Second look at r15 slice 5f: the fixes.

// review5fUpTo is the evidence in as it was when slot k of authority at was over: no frame of a
// later slot, nor of a later authority, is on any disk. Whatever held copies is gone.
func review5fUpTo(t *testing.T, w *crashWorld, in origintxn.RecoverInput, at int, k uint64) origintxn.RecoverInput {
	t.Helper()
	out := in
	out.Checkpoint, out.CheckpointInside, out.Equivalents = nil, false, nil
	out.Predecessors = slices.Clone(in.Predecessors[:at+1])
	if at+1 < len(in.Predecessors) {
		out.Successor = in.Predecessors[at+1]
	}
	hash, err := record.NormalAuthorityHash(in.Predecessors[at])
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range in.Predecessors {
		out.Gone = append(slices.Clone(out.Gone), a.Sequencer, a.OwnerPartner)
	}
	out.Journals, out.Witnesses = nil, nil
	for _, j := range in.Journals {
		kept := origintxn.Journal{Node: j.Node}
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			if ref.Stream.Epoch > in.Predecessors[at].Volumes[0].Epoch {
				continue
			}
			if s, ok := review5fSlot(t, raw); ok && s.Authority == hash && s.Serial > k {
				continue
			}
			kept.Frames = append(kept.Frames, raw)
		}
		out.Journals = append(out.Journals, kept)
		for _, a := range out.Predecessors {
			x, _ := w.witness(a, j.Node, kept.Frames)
			out.Witnesses = append(out.Witnesses, x)
		}
	}
	return out
}

// review5fMade is the checkpoint of slot k of authority at, made of nothing that came later.
func review5fMade(t *testing.T, w *crashWorld, in origintxn.RecoverInput, at int, k uint64) (record.MixedClosureCheckpoint, error) {
	t.Helper()
	early := review5fUpTo(t, w, in, at, k)
	r, err := origintxn.Recover(early)
	if err != nil {
		return record.MixedClosureCheckpoint{}, err
	}
	a := in.Predecessors[at]
	v := closure.View{Authority: a}
	for _, j := range early.Journals {
		for _, m := range a.Volumes {
			s := closure.Stream{Stream: streamUnder(a, j.Node, m.Volume), Anchor: 1}
			for _, raw := range j.Frames {
				ref, _ := record.NormalReference(raw)
				if ref.Stream != s.Stream {
					continue
				}
				s.Frames = append(s.Frames, raw)
				f, _ := record.DecodeNormal(raw)
				if p, ok := f.Payload.(record.SlotSelection); ok && p.Slot.Serial == k {
					v.Cut = record.SelectedRef{Slot: p.Slot, Certificate: ref}
				}
			}
			v.Streams = append(v.Streams, s)
		}
	}
	return closure.CaptureMixed(v, mixedMeta(), r.CheckpointFacts(v.Cut))
}

// review5fKinds are the kinds of the grants of authority at, by serial.
func review5fKinds(t *testing.T, in origintxn.RecoverInput, at int) map[uint64]uint16 {
	t.Helper()
	hash, err := record.NormalAuthorityHash(in.Predecessors[at])
	if err != nil {
		t.Fatal(err)
	}
	out := map[uint64]uint16{}
	for _, x := range in.Witnesses {
		for _, raw := range x.Ledger {
			if s, ok := review5fSlot(t, raw); ok && s.Authority == hash {
				ref, _ := record.NormalReference(raw)
				out[s.Serial] = ref.Kind
			}
		}
	}
	return out
}

// review5fProof offers the checkpoint of slot k of authority at to the recovery over in.
func review5fProof(t *testing.T, w *crashWorld, in origintxn.RecoverInput, at int, k uint64) (record.MixedClosureCheckpoint, error, bool) {
	t.Helper()
	c, err := review5fMade(t, w, in, at, k)
	if err != nil {
		return c, err, false
	}
	in.Checkpoint, in.CheckpointInside = &c, true
	_, err = origintxn.Recover(in)
	return c, err, true
}

func review5fAgainWorld(t *testing.T) *crashWorld {
	w := newCrashWorld(t, simulated(t, 5, vfs.Lose))
	w.ownWrites, w.others = true, true
	w.settle()
	w.setup(w.nodes[inO1])
	w.settle()
	return w
}

func (w *crashWorld) review5fEnds(a int, see func(origintxn.RecoverInput, *origintxn.Recovered)) {
	w.t.Helper()
	if a := w.node(w.authority.Sequencer); a != nil {
		w.crash(a)
	}
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, r *origintxn.Recovered) error {
		if see != nil {
			see(in, r)
		}
		return nil
	}
	if err := w.takeover(a, inB); err != nil {
		w.t.Fatal(err)
	}
	w.fresh = nil
}

// The first run of a successor: it repeats the session and the affinity, then the transaction that
// the authority before it left with a COMMIT decision. K behind the affinity is inside that run,
// which this A went on with and finished (part 10, item 5: "before a run's first slot or behind its
// last"). The redo stands in no frame below K of this authority and in no checkpoint, only in the
// journals of the authority before.
func TestReview5fAgainInsideTheFirstRunOfASuccessor(t *testing.T) {
	shown := map[bool]int{}
	for moves := 40; moves < 100; moves += 6 {
		w := review5fAgainWorld(t)
		w.rename(w.nodes[inO1], 1)
		w.settle()
		w.rename(w.nodes[inO1], 2)
		for range moves {
			w.move()
		}
		w.review5fEnds(inC, nil)
		w.settle()
		w.write(w.nodes[inO2])
		w.settle()
		w.review5fEnds(inA, func(in origintxn.RecoverInput, _ *origintxn.Recovered) {
			kinds := review5fKinds(t, in, 1)
			for k := uint64(1); kinds[k] != 0 && kinds[k] != record.TxnClaimKind; k++ {
				c, err, made := review5fProof(t, w, in, 1, k)
				if made && err == nil && kinds[k+1] == record.TxnClaimKind && len(c.Mixed.Open) == 1 {
					shown[c.Mixed.Open[0].Commit]++
				}
			}
		})
	}
	if len(shown) > 0 {
		t.Errorf("a checkpoint inside a first run is proven: %d with an undecided transaction, %d with a COMMIT decision", shown[false], shown[true])
	}
}

// A was inside a run and had granted its next phase when it died. The last chosen slot K is inside
// that run, and A had gone on: CaptureMixed refuses it ("a capture inside a run"), and so did the
// recovery before the fix of F3.
func TestReview5fAgainThePhaseGrantInFlight(t *testing.T) {
	tried, proven := 0, 0
	for moves := 8; moves < 60; moves++ {
		w := review5fAgainWorld(t)
		w.rename(w.nodes[inO1], 1)
		w.settle()
		w.rename(w.nodes[inO1], 2)
		for range moves {
			w.move()
		}
		w.review5fEnds(inC, func(in origintxn.RecoverInput, r *origintxn.Recovered) {
			kinds := review5fKinds(t, in, 0)
			chosen := uint64(0)
			for _, j := range in.Journals {
				for _, raw := range j.Frames {
					f, _ := record.DecodeNormal(raw)
					if p, ok := f.Payload.(record.NormalResult); ok {
						chosen = max(chosen, p.Selected.Slot.Serial)
					}
				}
			}
			if kinds[chosen+1] == 0 || len(r.Transactions()) != 2 || r.Transactions()[1].Outcome != nil {
				return
			}
			c, err, made := review5fProof(t, w, in, 0, chosen)
			if !made {
				return
			}
			tried++
			if err == nil && len(c.Mixed.Open) == 1 {
				proven++
			}
		})
	}
	t.Logf("%d places with a phase grant in flight, %d proven", tried, proven)
	if proven > 0 {
		t.Errorf("%d of %d checkpoints inside a run with a phase grant behind them are proven", proven, tried)
	}
}

// Honest places: behind a claim that its origin declined (it has no effect), a declined write, and
// between runs with work of A's own. Each is proven, and each place behind a chosen claim and
// before its result is not.
func TestReview5fAgainEveryPlaceBetweenRuns(t *testing.T) {
	w := review5fAgainWorld(t)
	w.write(w.nodes[inO2])
	w.settle()
	w.rename(w.nodes[inO1], 1)
	w.settle()
	w.nodes[inO1].origin.Decline = 1 // the claim, which A then grants again in the same run
	w.rename(w.nodes[inO1], 2)
	w.settle()
	w.reviewDecline(w.nodes[inO2])
	w.settle()
	w.rename(w.nodes[inA], 3)
	w.settle()
	w.write(w.nodes[inO1])
	w.settle()
	w.review5fEnds(inC, func(in origintxn.RecoverInput, whole *origintxn.Recovered) {
		kinds := review5fKinds(t, in, 0)
		inRun, proven, refused, declined := false, 0, 0, 0
		for k := uint64(1); kinds[k] != 0; k++ {
			switch kinds[k] {
			case record.TxnClaimKind:
				inRun = kinds[k+1] == record.TxnBindKind // nothing of a declined one is needed later
				if !inRun {
					declined++
				}
			case record.TxnResultKind:
				inRun = false
			}
			_, err, made := review5fProof(t, w, in, 0, k)
			if !made && k > 2 {
				t.Errorf("slot %d of kind %d: not made: %v", k, kinds[k], err)
			} else if made && (err == nil) == inRun {
				t.Errorf("slot %d of kind %d, inside a run %t: %v", k, kinds[k], inRun, err)
			} else if err == nil {
				proven++
			} else {
				refused++
			}
		}
		t.Logf("%d proven, %d refused, %d declined claims, %d transactions", proven, refused, declined, len(whole.Transactions()))
		if declined == 0 {
			t.Error("no claim was declined")
		}
	})
}

// O has the fragment, and in the second case also the choice, of a write that A had granted behind
// K when it died. Nobody had an answer. In the second case an earlier recovery ended the authority
// at K, so the choice decides nothing. No source cut may take in either frame.
func TestReview5fAgainFramesOfASlotThatNobodyChose(t *testing.T) {
	for name, choice := range map[string]bool{"a fragment alone": false, "a choice behind the kept end": true} {
		w := review5fAgainWorld(t)
		w.write(w.nodes[inO2])
		w.settle()
		w.write(w.nodes[inO2])
		if e, err := w.machine.Step(t.Context()); err != nil || e.Kind != sequencer.Granted {
			t.Fatalf("%+v %v", e, err)
		}
		sent := w.f.net.sent[len(w.f.net.sent)-1]
		o := w.nodes[inO2]
		ref, g := decodeGrant(t, sent.frame)
		put := func(payload any) (out record.NormalRef) {
			if err := o.place(volume, func(at uint64) ([]byte, record.NormalRef, error) {
				r, raw := w.f.encode(w.journal(o.launch.Node, volume), o.launch, at, g.Operation, payload)
				out = r
				return raw, r, nil
			}); err != nil {
				t.Fatal(err)
			}
			return out
		}
		k := g.Slot.Serial - 1
		fragment, frames := put(record.OriginFragment{GrantBytes: sent.frame}), uint64(1)
		if choice {
			put(record.OriginChoice{Grant: ref, Slot: g.Slot, Choice: 2, Fragment: []record.NormalRef{fragment}})
			frames++
		}
		a := w.authority
		w.crash(w.node(w.authority.Sequencer))
		if choice {
			hash, err := record.NormalAuthorityHash(a)
			if err != nil {
				t.Fatal(err)
			}
			w.equiv = append(w.equiv, origintxn.Equivalent{Authority: hash, Holder: a.Sequencer, Missing: o.launch.Node, EndsAt: &k})
		}
		w.review5fEnds(inC, func(in origintxn.RecoverInput, _ *origintxn.Recovered) {
			c, err := review5fMade(t, w, in, 0, k)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			in.Checkpoint, in.CheckpointInside = &c, true
			if _, err := origintxn.Recover(in); err != nil {
				t.Fatalf("%s: the honest one: %v", name, err)
			}
			for by := uint64(1); by <= frames; by++ {
				long := c
				long.Manifest.Sources = slices.Clone(c.Manifest.Sources)
				moved := false
				for i := range long.Manifest.Sources {
					s := &long.Manifest.Sources[i]
					for _, x := range in.Witnesses {
						for _, e := range x.Disk.Ends {
							if s.Stream == fragment.Stream && e.Stream == s.Stream && x.Disk.Node == o.launch.Node && !moved {
								last, ok := e.Frames[s.Through+by]
								if !ok {
									t.Fatalf("%s: no frame there", name)
								}
								s.Through, s.Last, moved = s.Through+by, &last, true
							}
						}
					}
				}
				in.Checkpoint = &long
				if _, err := origintxn.Recover(in); err == nil || !moved {
					t.Errorf("%s: a cut that takes in %d frames behind K is proven (%t)", name, by, moved)
				}
			}
		})
	}
}
