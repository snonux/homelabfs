package sequencer_test

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Independent review of r15 slice 6a.

// review6aPlace is the place K of authority at in the evidence in: every stream up to right before
// its first frame of a later slot. ok is false if nobody certified K.
func review6aPlace(t *testing.T, in origintxn.RecoverInput, at int, k uint64) (p origintxn.Prefix, ok bool) {
	t.Helper()
	a := in.Predecessors[at]
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range in.Journals {
		for _, v := range a.Volumes {
			s := record.SourceCut{Stream: streamUnder(a, j.Node, v.Volume), Anchor: 1}
			for _, raw := range j.Frames {
				ref, err := record.NormalReference(raw)
				if err != nil {
					t.Fatal(err)
				}
				if ref.Stream != s.Stream {
					continue
				}
				if slot, named := review5fSlot(t, raw); named && slot.Authority == hash && slot.Serial > k {
					break
				}
				s.Through, s.Last = ref.Sequence, &ref
				f, _ := record.DecodeNormal(raw)
				if c, is := f.Payload.(record.SlotSelection); is && c.Slot.Serial == k {
					p.Cut, ok = record.SelectedRef{Slot: c.Slot, Certificate: ref}, true
				}
			}
			p.Sources = append(p.Sources, s)
		}
	}
	return p, ok
}

// review6aDied is the evidence of a recovery behind authority at, had it died with its streams at p.
func review6aDied(t *testing.T, w *crashWorld, in origintxn.RecoverInput, at int, p origintxn.Prefix) origintxn.RecoverInput {
	t.Helper()
	out := in
	out.Equivalents, out.Predecessors = nil, slices.Clone(in.Predecessors[:at+1])
	if at+1 < len(in.Predecessors) {
		out.Successor = in.Predecessors[at+1]
	}
	out.Gone = slices.Clone(in.Gone)
	for _, a := range out.Predecessors {
		out.Gone = append(out.Gone, a.Sequencer, a.OwnerPartner)
	}
	out.Journals, out.Witnesses = nil, nil
	for _, j := range in.Journals {
		kept := origintxn.Journal{Node: j.Node}
		for _, raw := range j.Frames {
			ref, _ := record.NormalReference(raw)
			if ref.Stream.Epoch > in.Predecessors[at].Volumes[0].Epoch {
				continue
			}
			if i := slices.IndexFunc(p.Sources, func(s record.SourceCut) bool { return s.Stream == ref.Stream }); i >= 0 && ref.Sequence > p.Sources[i].Through {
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

// review6aSame compares all that a checkpoint and the images are made from.
func review6aSame(t *testing.T, name string, p origintxn.Prefix, got, died *origintxn.Recovered) {
	t.Helper()
	for what, x := range map[string][2]any{
		"facts": {got.CheckpointFacts(p.Cut), died.CheckpointFacts(p.Cut)}, "effects": {got.Effects(), died.Effects()}, "baseline": {got.Baseline(), died.Baseline()},
		"transactions": {got.Transactions(), died.Transactions()}, "own": {got.OwnWrites(), died.OwnWrites()}, "others": {got.OthersWrites(), died.OthersWrites()},
		"operations": {got.Operations(), died.Operations()}, "generation": {got.Generation(), died.Generation()},
	} {
		if !reflect.DeepEqual(x[0], x[1]) {
			t.Fatalf("%s: other %s:\n%+v\n%+v", name, what, x[0], x[1])
		}
	}
}

// review6aHistory is a random chain with writes, declines, own writes, rejected requests, floors,
// sessions that close, and authorities that die inside a run.
func review6aHistory(t *testing.T, seed uint64, links int, end func(*crashWorld, origintxn.RecoverInput)) {
	t.Helper()
	r := rand.New(rand.NewPCG(seed, 61)) //nolint:gosec // seeded
	w := newCrashWorld(t, simulated(t, seed, vfs.Lose))
	w.ownWrites, w.others = true, true
	w.settle()
	w.setup(w.nodes[inO1])
	w.settle()
	number, floor := uint64(0), uint64(0)
	for link := range links {
		for range 2 + r.IntN(3) {
			o := w.nodes[[]int{inO1, inO2, inA}[r.IntN(3)]]
			w.settle()
			if s := w.seq.Session(w.session); !s.Open || !s.Settled {
				break
			}
			w.write(w.nodes[[]int{inO1, inO2}[r.IntN(2)]])
			w.settle()
			if r.IntN(2) == 0 {
				w.reviewDecline(w.nodes[inO1])
				w.settle()
			}
			number++
			if r.IntN(4) == 0 {
				w.plans.reject = fsapi.TransactionCode(1)
			}
			if r.IntN(4) == 0 {
				w.nodes[inO1].origin.Decline, o = 1, w.nodes[inO1]
			}
			w.rename(o, number)
			w.settle()
			w.plans.reject = 0
			if w.done(number) && r.IntN(2) == 0 && number > floor {
				if err := w.seq.RetireSession(o.launch, w.op(o), w.session, number); err != nil {
					t.Fatal(err)
				}
				floor = number
				w.settle()
			}
			if r.IntN(2) == 0 {
				other := w.session
				other.Nonce = uid(byte(100 + number))
				if err := w.seq.OpenSession(o.launch, w.op(o), other, record.Credentials{UID: 1000, GID: 1000}); err != nil {
					t.Fatal(err)
				}
				w.settle()
				if r.IntN(2) == 0 {
					_ = w.seq.CloseSession(o.launch, w.op(o), other)
					w.settle()
				}
			}
		}
		if r.IntN(2) == 0 {
			w.settle()
			for range 1 + r.IntN(3) {
				w.ownWrite(r.IntN(3) > 0)
			}
			w.crash(w.node(w.authority.OwnerPartner))
		} else if s := w.seq.Session(w.session); s.Open && s.Settled {
			number++
			w.rename(w.nodes[inO1], number)
			for range r.IntN(70) {
				w.move()
			}
		}
		w.crash(w.node(w.authority.Sequencer))
		w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, _ *origintxn.Recovered) error {
			if link == links-1 {
				end(w, in)
			}
			return nil
		}
		if err := w.takeover([]int{inC, inA}[link%2], inB); err != nil {
			t.Fatal(err)
		}
		w.settle()
	}
}

// Every slot of every authority: the prefix there is what a recovery finds if A dies with exactly
// those streams, also in the middle of the first run of a successor and between the two halves
// of an affinity.
func TestReview6aEverySlot(t *testing.T) {
	same, refused := 0, map[string]int{}
	for seed := range uint64(2) {
		review6aHistory(t, seed, 3, func(w *crashWorld, in origintxn.RecoverInput) {
			for at := range in.Predecessors {
				kinds := review5fKinds(t, in, at)
				running := runningEvidence(t, in, at)
				for k := uint64(1); kinds[k] != 0; k++ {
					p, ok := review6aPlace(t, in, at, k)
					if !ok {
						continue
					}
					died, errD := origintxn.Recover(review6aDied(t, w, in, at, p))
					got, err := origintxn.RecoverPrefix(running, p)
					open := errD == nil && slices.ContainsFunc(died.Transactions(), func(x origintxn.RecoveredTransaction) bool { return x.Outcome == nil })
					switch {
					case err == nil && errD == nil && !open:
						same++
						review6aSame(t, "", p, got, died)
					case err == nil:
						t.Fatalf("seed %d authority %d slot %d kind %d: taken, but the recovery there: open %t, %v", seed, at, k, kinds[k], open, errD)
					case errD == nil && !open:
						refused[strings.SplitN(err.Error(), ":", 3)[2]]++
						t.Logf("seed %d authority %d slot %d kind %d of %d: refused: %v", seed, at, k, kinds[k], len(kinds), err)
					case open && !errors.Is(err, origintxn.ErrUnsupported):
						t.Logf("seed %d authority %d slot %d: open, refused by %v", seed, at, k, err)
					}
				}
			}
		})
	}
	t.Logf("%d the same; refused although a recovery there is whole: %v", same, refused)
	if same == 0 {
		t.Fatal("nothing shown")
	}
}

// The journal of an admitted node that is not handed in, and that no source names.
func TestReview6aAMissingJournal(t *testing.T) {
	taken, refused, withFrames := 0, 0, 0
	review6aHistory(t, 1, 2, func(w *crashWorld, in origintxn.RecoverInput) {
		at := len(in.Predecessors) - 1
		kinds := review5fKinds(t, in, at)
		for k := uint64(1); kinds[k] != 0; k++ {
			p, ok := review6aPlace(t, in, at, k)
			if !ok {
				continue
			}
			running := runningEvidence(t, in, at)
			whole, err := origintxn.RecoverPrefix(running, p)
			if err != nil {
				continue
			}
			for _, n := range w.nodes {
				less, q := running, p
				frames := 0
				q.Sources = slices.DeleteFunc(slices.Clone(p.Sources), func(s record.SourceCut) bool {
					if s.Stream.Origin == n.launch.Node {
						frames += int(s.Through)
					}
					return s.Stream.Origin == n.launch.Node
				})
				less.Journals = slices.Clone(running.Journals)
				for i, j := range less.Journals { // its journal of the running authority alone
					if j.Node == n.launch.Node {
						less.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
							ref, _ := record.NormalReference(raw)
							return ref.Stream.Epoch == in.Predecessors[at].Volumes[0].Epoch
						})
					}
				}
				got, err := origintxn.RecoverPrefix(less, q)
				if err != nil {
					refused++
					continue
				}
				taken++
				if frames > 0 {
					withFrames++
				}
				review6aSame(t, "", p, got, whole)
			}
		}
	})
	t.Logf("%d taken, %d of them although the journal has frames, %d refused", taken, withFrames, refused)
}

// A replica that wrote nothing but holds copies of A's frames: its sealed disk makes statements
// (survey.Seal), and so it left a trace under the authority. The prefix makes its disks up without
// one, so a start that was made from it would say that the node left no trace: none is made.
func TestReview6aTheTraceOfAReplica(t *testing.T) {
	w := review5fWorld(t, review5fFirst)
	w.crash(w.node(w.authority.Sequencer))
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, _ *origintxn.Recovered) error {
		p := origintxn.Prefix{}
		for k := uint64(1); ; k++ {
			q, ok := review6aPlace(t, in, 0, k)
			if !ok {
				break
			}
			p = q
		}
		c := w.nodes[inC].launch.Node
		died := in
		died.Witnesses = slices.Clone(in.Witnesses)
		for i, x := range died.Witnesses { // what survey.Seal says of a copy
			if x.Disk.Node == c {
				for _, s := range p.Sources {
					if s.Stream.Origin == in.Predecessors[0].Sequencer.Node && s.Last != nil {
						died.Witnesses[i].Disk.Statements = append(died.Witnesses[i].Disk.Statements, selection.Statement{Stream: s.Stream, Through: s.Through, Frame: s.Last})
					}
				}
			}
		}
		r, err := origintxn.Recover(died)
		if err != nil {
			t.Fatal(err)
		}
		y, err := r.StartFacts(p.Cut, startImages)
		if err != nil || !slices.Contains(y.Start.Alive[0].Nodes, c) {
			t.Fatalf("the recovery there does not say that C is alive: %v", err)
		}
		// The prefix cannot say that C is alive. Its start (6b) is one that a recovery reads on
		// behind, and the seal of C's disk then adds it.
		s, _, err := w.startInside(runningEvidence(t, in, 0), p)
		if err != nil || slices.Contains(s.Checkpoint.Mixed.Start.Alive[0].Nodes, c) {
			t.Fatalf("the start of the prefix: %v", err)
		}
		if r, err = origintxn.Recover(w.trimmedTo(died, 0, s)); err != nil {
			t.Fatal(err)
		}
		if z, err := r.StartFacts(p.Cut, startImages); err != nil || !reflect.DeepEqual(z, y) {
			t.Errorf("the recovery from the start inside does not say that C is alive: %+v %v", z.Start, err)
		}
		return nil
	}
	if err := w.takeover(inC, inB); err != nil {
		t.Fatal(err)
	}
}

// Item 4 of part 12: each node "reads the prefix from its own disk, its own journal and its copies
// of the others'". B has every frame of every node, but only its own sealed disk of the authority
// before. So it waits: that evidence, or a start behind that authority, must be handed to it.
func TestReview6aBAloneBehindATakeover(t *testing.T) {
	insideRun(t, 1, 14, func(w *crashWorld, in origintxn.RecoverInput, _ *origintxn.Recovered) {
		at := len(in.Predecessors) - 1
		var p origintxn.Prefix
		running, found := runningEvidence(t, in, at), false
		for k := uint64(1); ; k++ {
			q, ok := review6aPlace(t, in, at, k)
			if !ok {
				break
			}
			if _, err := origintxn.RecoverPrefix(running, q); err == nil {
				p, found = q, true
			}
		}
		if at == 0 || !found {
			t.Skipf("authority %d, %t", at, found)
		}
		running.Equivalents = nil
		running.Witnesses = slices.DeleteFunc(slices.Clone(running.Witnesses), func(x origintxn.Witness) bool { return x.Disk.Node != w.nodes[inB].launch.Node })
		if _, err := origintxn.RecoverPrefix(running, p); !errors.Is(err, origintxn.ErrWaiting) {
			t.Errorf("authority %d slot %d: %v", at, p.Cut.Slot.Serial, err)
		}
	})
}
