package sequencer_test

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Independent review of r15 slice 5f.

// review5fSlot names the slot that a frame belongs to, acceptances and fragments included.
func review5fSlot(t *testing.T, raw []byte) (record.OrderedSlot, bool) {
	t.Helper()
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	switch p := r.Payload.(type) {
	case record.OriginFragment:
		return review5fSlot(t, p.GrantBytes)
	case record.NormalGrant:
		return p.Slot, true
	case record.OriginChoice:
		return p.Slot, true
	case record.SlotSelection:
		return p.Slot, true
	case record.NormalResult:
		return p.Selected.Slot, true
	case record.MemoryAcceptance:
		return p.Slot, true
	}
	if h, ok := record.PhaseGrant(r.Payload); ok {
		return h.Slot, true
	}
	return record.OrderedSlot{}, false
}

// review5fCut is the honest checkpoint of the history that before makes, by the A that died there.
func review5fCut(t *testing.T, before func(*crashWorld)) (c record.MixedClosureCheckpoint) {
	t.Helper()
	w := review5fWorld(t, before)
	w.crash(w.node(w.authority.Sequencer))
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, r *origintxn.Recovered) error {
		e, ok := w.capturedEnd(in, r)
		if !ok {
			t.Fatal("no checkpoint there")
		}
		c = e.checkpoint
		return nil
	}
	if err := w.takeover(inC, inB); err != nil {
		t.Fatal(err)
	}
	return c
}

func review5fWorld(t *testing.T, before func(*crashWorld)) *crashWorld {
	w := newCrashWorld(t, simulated(t, 5, vfs.Lose))
	w.ownWrites, w.others = true, true
	w.settle()
	w.setup(w.nodes[inO1])
	w.settle()
	before(w)
	return w
}

func review5fFirst(w *crashWorld) {
	w.write(w.nodes[inO2])
	w.settle()
	w.rename(w.nodes[inO1], 1)
	w.settle()
}

// review5fEnd is what the recovery behind the same history sees, which goes on with after.
func review5fEnd(t *testing.T, after func(*crashWorld), see func(*crashWorld, origintxn.RecoverInput, *origintxn.Recovered)) {
	t.Helper()
	w := review5fWorld(t, review5fFirst)
	after(w)
	w.crash(w.node(w.authority.Sequencer))
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, r *origintxn.Recovered) error {
		see(w, in, r)
		return nil
	}
	if err := w.takeover(inC, inB); err != nil {
		t.Fatal(err)
	}
}

// A made a checkpoint at a slot that was over, granted the next slot, and died before anybody
// chose it. Text: "the checkpoint may be at any slot of its authority that was over".
func TestReview5fAGrantInFlightBehindTheCheckpoint(t *testing.T) {
	c := review5fCut(t, review5fFirst)
	for name, after := range map[string]func(*crashWorld){
		"granted and never chosen": func(w *crashWorld) {
			w.write(w.nodes[inO2])
			if e, err := w.machine.Step(t.Context()); err != nil || e.Kind != sequencer.Granted {
				t.Fatalf("%+v %v", e, err)
			}
		},
		"a slot that was over, and another in flight": func(w *crashWorld) {
			w.write(w.nodes[inO1])
			w.settle()
			w.write(w.nodes[inO2])
			if e, err := w.machine.Step(t.Context()); err != nil || e.Kind != sequencer.Granted {
				t.Fatalf("%+v %v", e, err)
			}
		},
	} {
		review5fEnd(t, after, func(_ *crashWorld, in origintxn.RecoverInput, whole *origintxn.Recovered) {
			grants := 0
			for _, x := range in.Witnesses {
				grants = max(grants, len(x.Ledger))
			}
			in.Checkpoint, in.CheckpointInside = &c, true
			_, err := origintxn.Recover(in)
			t.Logf("%s: K=%d, %d grants in the ledger, %d effects: %v", name, c.Manifest.Cut.Slot.Serial, grants, len(whole.Effects()), err)
			if err != nil {
				t.Errorf("%s: an honest checkpoint is refused: %v", name, err)
			}
		})
	}
}

// review5fSame compares all that a successor takes from a recovery.
func review5fSame(t *testing.T, a, b *origintxn.Recovered) {
	t.Helper()
	place := record.SelectedRef{Slot: record.OrderedSlot{Serial: 1}}
	for name, x := range map[string][2]any{
		"baseline": {a.Baseline(), b.Baseline()}, "generation": {a.Generation(), b.Generation()}, "transactions": {a.Transactions(), b.Transactions()},
		"visible": {a.Visible(), b.Visible()}, "effects": {a.Effects(), b.Effects()}, "own": {a.OwnWrites(), b.OwnWrites()}, "others": {a.OthersWrites(), b.OthersWrites()},
		"operations": {a.Operations(), b.Operations()}, "sessions": {a.Sessions(), b.Sessions()}, "volatile": {a.Volatile(), b.Volatile()},
		"unledgered": {a.Unledgered(), b.Unledgered()}, "facts": {a.CheckpointFacts(place), b.CheckpointFacts(place)},
	} {
		if !reflect.DeepEqual(x[0], x[1]) {
			t.Fatalf("%s differ with a checkpoint inside", name)
		}
	}
}

// Every checkpoint of a longer random history (declined writes, own writes, crashes inside a slot):
//   - it is proven, at its place, and nothing of the recovery differs from one without it;
//   - its effects are the first ones of the whole, entry by entry;
//   - whatever longer source cut of one stream the proof takes, no frame of a later slot that
//     somebody chose is in it, acceptances and fragments included.
func TestReview5fEveryCutAndTheWholeHistory(t *testing.T) {
	type made struct {
		linkEnd
		prefix []origintxn.Effect
	}
	inside, longer, unchosen, refusedLast := 0, 0, 0, 0
	for seed := uint64(40); seed < 42; seed++ {
		run := func(stop int, end func(*crashWorld, origintxn.RecoverInput, *origintxn.Recovered)) (steps int) {
			r := rand.New(rand.NewPCG(seed, 99)) //nolint:gosec // seeded
			w := newCrashWorld(t, simulated(t, seed, vfs.Lose))
			w.ownWrites, w.others = true, true
			w.settle()
			w.setup(w.nodes[inO1])
			w.settle()
			w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, now *origintxn.Recovered) error {
				if stop < 0 || steps == stop {
					end(w, in, now)
				}
				return nil
			}
			number := uint64(0)
			for link := range 2 {
				for range 7 + r.IntN(4) {
					if steps == stop {
						break
					}
					steps++
					k := r.IntN(6)
					own := seed%2 == 0 // B does not hear of the harness's own writes, so A has no transactions then
					switch {
					case k == 0:
						w.reviewDecline(w.nodes[inO2])
					case k == 1:
						w.write(w.nodes[[]int{inO1, inO2}[r.IntN(2)]])
					case k == 2 && own:
						w.ownWrite(r.IntN(2) == 0)
					case k == 3:
						for range r.IntN(5) {
							w.move()
						}
						w.settle()
					default:
						number++
						o := []int{inO1, inA, inO2}[r.IntN(3)]
						if own && o == inA {
							o = inO2
						}
						w.rename(w.nodes[o], number)
					}
					w.settle()
				}
				if steps != stop { // it dies inside a slot, or inside a run
					if r.IntN(2) == 0 {
						number++
						w.rename(w.nodes[inO1], number)
						for range r.IntN(60) {
							w.move()
						}
					} else {
						w.write(w.nodes[inO2])
						_, _ = w.machine.Step(t.Context())
					}
				}
				w.crash(w.node(w.authority.OwnerPartner)) // the harness's own writes do not pass its memory
				w.crash(w.node(w.authority.Sequencer))
				if err := w.takeover([]int{inC, inA}[link%2], inB); err != nil {
					t.Fatalf("seed %d stop %d: %v", seed, stop, err)
				}
				if steps == stop {
					return steps
				}
				w.settle()
			}
			return steps
		}
		steps := run(-1, func(*crashWorld, origintxn.RecoverInput, *origintxn.Recovered) {})
		var all []made
		for stop := 1; stop < steps; stop += 2 {
			run(stop, func(w *crashWorld, in origintxn.RecoverInput, r *origintxn.Recovered) {
				if e, ok := w.capturedEnd(in, r); ok {
					all = append(all, made{e, r.Effects()})
				}
			})
		}
		run(-1, func(_ *crashWorld, in origintxn.RecoverInput, whole *origintxn.Recovered) {
			frames := map[record.OriginStream][][]byte{}
			for _, j := range in.Journals {
				for _, raw := range j.Frames {
					ref, _ := record.NormalReference(raw)
					frames[ref.Stream] = append(frames[ref.Stream], raw)
				}
			}
			chosen := map[record.OrderedSlot]bool{}
			for _, list := range frames {
				for _, raw := range list {
					f, _ := record.DecodeNormal(raw)
					if p, ok := f.Payload.(record.OriginChoice); ok {
						chosen[p.Slot] = true
					}
				}
			}
			for _, e := range all {
				if e.at >= len(in.Predecessors) {
					continue
				}
				c := e.checkpoint
				if h, err := record.NormalAuthorityHash(in.Predecessors[e.at]); err != nil || h != c.Manifest.Authority {
					t.Fatal("another history")
				}
				in.Checkpoint, in.CheckpointInside = &c, true
				got, err := origintxn.Recover(in)
				if err != nil {
					last := true
					for s := range chosen {
						last = last && (s.Authority != c.Manifest.Authority || s.Serial <= c.Manifest.Cut.Slot.Serial)
					}
					if !last {
						t.Fatalf("seed %d slot %d: %v", seed, c.Manifest.Cut.Slot.Serial, err)
					}
					refusedLast++ // finding 1
					continue
				}
				inside++
				review5fSame(t, got, whole)
				if n := got.CheckpointEffects(); n != len(e.prefix) || !reflect.DeepEqual(got.Effects()[:n], e.prefix) {
					t.Fatalf("seed %d slot %d: the effects at the checkpoint are not the first ones", seed, c.Manifest.Cut.Slot.Serial)
				}
				for i, s := range c.Manifest.Sources {
					for through := s.Through + 1; through <= min(s.Through+7, uint64(len(frames[s.Stream]))); through++ {
						long := c
						long.Manifest.Sources = slices.Clone(c.Manifest.Sources)
						last, err := record.NormalReference(frames[s.Stream][through-1])
						if err != nil || last.Sequence != through {
							t.Fatal("not the frame", err)
						}
						long.Manifest.Sources[i].Through, long.Manifest.Sources[i].Last = through, &last
						in.Checkpoint = &long
						if _, err := origintxn.Recover(in); err != nil {
							continue
						}
						longer++
						for _, raw := range frames[s.Stream][s.Through:through] {
							slot, ok := review5fSlot(t, raw)
							if !ok || slot.Serial <= c.Manifest.Cut.Slot.Serial {
								continue
							}
							if chosen[slot] {
								f, _ := record.DecodeNormal(raw)
								t.Fatalf("seed %d slot %d: a cut takes in a %T of chosen slot %d", seed, c.Manifest.Cut.Slot.Serial, f.Payload, slot.Serial)
							}
							unchosen++
						}
					}
				}
			}
		})
	}
	t.Logf("%d proven inside or at the end, %d refused at the last slot, %d longer cuts taken, %d frames of later slots that nobody chose in them", inside, refusedLast, longer, unchosen)
	if inside == 0 {
		t.Fatal("nothing shown")
	}
}

// O's disk came back without the choice of a later write, but with its fragment. A's certificate
// stands for the choice, so the write is in the history. A source cut that takes in the fragment
// takes in a frame of a later slot, which the text (item 7, 5f) says is refused.
func TestReview5fAFragmentWhoseChoiceIsOnlyInACertificate(t *testing.T) {
	c := review5fCut(t, review5fFirst)
	for name, x := range map[string]struct {
		after func(*crashWorld)
		drop  int // frames that O's disk lost
	}{
		"the choice is lost, A's certificate has it": {func(w *crashWorld) { w.write(w.nodes[inO2]); w.settle() }, 2},
	} {
		review5fEnd(t, x.after, func(w *crashWorld, in origintxn.RecoverInput, whole *origintxn.Recovered) {
			o := w.nodes[inO2].launch.Node
			var lost record.OriginStream
			for i, j := range in.Journals {
				if j.Node == o {
					in.Journals[i].Frames = j.Frames[:len(j.Frames)-x.drop]
				}
			}
			for i, s := range in.Witnesses {
				for k, e := range s.Disk.Ends {
					if s.Disk.Node == o && e.Stream.Volume == volume {
						lost = e.Stream
						for range x.drop {
							delete(e.Frames, e.Through)
							e.Through--
						}
						in.Witnesses[i].Disk.Ends[k] = e
					}
				}
			}
			plain, err := origintxn.Recover(in)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if len(plain.OthersWrites()) != len(whole.OthersWrites()) {
				t.Fatal("the write is not in the history")
			}
			in.Checkpoint, in.CheckpointInside = &c, true
			got, err := origintxn.Recover(in)
			if err != nil {
				t.Fatalf("%s: the honest one: %v", name, err)
			}
			review5fSame(t, got, plain)
			long := c
			long.Manifest.Sources = slices.Clone(c.Manifest.Sources)
			for i, s := range long.Manifest.Sources {
				if s.Stream != lost {
					continue
				}
				for _, y := range in.Witnesses {
					for _, e := range y.Disk.Ends {
						if e.Stream == lost && y.Disk.Node == o && e.Through == s.Through+1 {
							last := e.Frames[e.Through]
							long.Manifest.Sources[i].Through, long.Manifest.Sources[i].Last = e.Through, &last
						}
					}
				}
			}
			in.Checkpoint = &long
			if reflect.DeepEqual(long.Manifest.Sources, c.Manifest.Sources) {
				t.Fatal("no longer cut")
			}
			if _, err := origintxn.Recover(in); err == nil {
				t.Errorf("%s: a source cut that takes in the fragment of a later slot is proven", name)
			} else {
				t.Logf("%s: refused: %v", name, err)
			}
		})
	}
}

// K between two slots of a run that then went on under the same A. Part 10, item 5: "never inside
// a run". The facts are those at K, but the claim, the bind and the prepared redo of a transaction
// that commits behind K stand below K only, and no checkpoint carries them.
func TestReview5fACheckpointInsideARun(t *testing.T) {
	proven, refused := map[bool]int{}, map[bool]int{} // by: the decision was there
	for n := 6; n < 90; n += 4 {
		into := func(w *crashWorld) {
			review5fFirst(w)
			w.rename(w.nodes[inO1], 2)
			for range n {
				w.move()
			}
		}
		w := review5fWorld(t, into)
		w.crash(w.node(w.authority.Sequencer))
		var c *record.MixedClosureCheckpoint
		w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, r *origintxn.Recovered) error {
			if e, ok := w.capturedEnd(in, r); ok && len(e.checkpoint.Mixed.Open) > 0 {
				c = &e.checkpoint
			}
			return nil
		}
		if err := w.takeover(inC, inB); err != nil {
			t.Fatal(err)
		}
		if c == nil {
			continue
		}
		w = review5fWorld(t, into)
		w.settle()
		w.crash(w.node(w.authority.Sequencer))
		w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, whole *origintxn.Recovered) error {
			in.Checkpoint, in.CheckpointInside = c, true
			got, err := origintxn.Recover(in)
			if errors.Is(err, origintxn.ErrUnsupported) && strings.Contains(err.Error(), "inside the run of request 2") {
				refused[c.Mixed.Open[0].Commit]++
				return nil
			}
			if err != nil {
				t.Fatalf("%d moves into the run: %v", n, err)
			}
			review5fSame(t, got, whole)
			if got.CheckpointEffects() != len(got.Effects())-1 {
				t.Fatalf("%d of %d effects", got.CheckpointEffects(), len(got.Effects()))
			}
			proven[c.Mixed.Open[0].Commit]++
			return nil
		}
		if err := w.takeover(inC, inB); err != nil {
			t.Fatal(err)
		}
	}
	if refused[false] == 0 || refused[true] == 0 {
		t.Errorf("no place inside a run was tried: %v", refused)
	}
	if len(proven) > 0 {
		t.Errorf("a checkpoint inside a run is proven: %d places before the decision, %d behind a COMMIT decision", proven[false], proven[true])
	}
}
