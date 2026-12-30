package sequencer_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// handedOn is the evidence in in as another node gets it: from the store of the node that led the
// takeover, put into its own store, and read there after a power cut.
func handedOn(t *testing.T, in origintxn.RecoverInput) origintxn.Takeover {
	t.Helper()
	out, err := origintxn.TakeoverOf(in)
	if err != nil {
		t.Fatal(err)
	}
	_, successor, err := out.Lineage()
	if err != nil {
		t.Fatal(err)
	}
	var digest record.Hash
	for node := range 2 {
		d, err := vfs.NewSimulator(vfs.Config{Seed: uint64(node), DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose}) //nolint:gosec // small
		if err != nil {
			t.Fatal(err)
		}
		s, err := keepstore.OpenTakeovers(t.Context(), d, "takeovers", keepstore.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(s.Keep(t.Context(), out), s.Close()); err != nil {
			t.Fatal(err)
		}
		d.Crash()
		if s, err = keepstore.OpenTakeovers(t.Context(), d, "takeovers", keepstore.Limits{}); err != nil {
			t.Fatal(err)
		}
		var ok bool
		if out, ok, err = s.Load(t.Context(), successor); err != nil || !ok {
			t.Fatalf("%v %v", ok, err)
		}
		if h, ok := s.Digest(successor); !ok || node > 0 && h != digest {
			t.Fatal("the same evidence has another digest on another node")
		} else {
			digest = h
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// sameRecovery compares all that a recovery says.
func sameRecovery(t *testing.T, name string, got, want *origintxn.Recovered) {
	t.Helper()
	next := record.SelectedRef{Slot: record.OrderedSlot{Serial: 1}}
	a, errA := got.StartFacts(next, startImages)
	b, errB := want.StartFacts(next, startImages)
	for what, x := range map[string][2]any{
		"baseline": {got.Baseline(), want.Baseline()}, "effects": {got.Effects(), want.Effects()}, "what it keeps": {got.Volatile(), want.Volatile()},
		"facts": {got.CheckpointFacts(next), want.CheckpointFacts(next)}, "start": {a, b}, "ledgers": {got.Unledgered(), want.Unledgered()},
	} {
		if !reflect.DeepEqual(x[0], x[1]) {
			t.Fatalf("%s: other %s: %+v, want %+v", name, what, x[0], x[1])
		}
	}
	if (errA == nil) != (errB == nil) {
		t.Fatalf("%s: a start: %v, want %v", name, errA, errB)
	}
}

// takeoverWorld is a history of three authorities with a grant that nobody chose, and see gets the
// evidence of the last takeover, first whole and then with a copy in place of one disk.
func takeoverWorld(t *testing.T, see func(w *crashWorld, in, whole origintxn.RecoverInput)) {
	t.Helper()
	w := review5fWorld(t, review5fFirst)
	for range 3 {
		w.write(w.nodes[inO2])
		w.settle()
	}
	w.write(w.nodes[inO2])
	if _, err := w.machine.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.review5fEnds(inC, nil)
	w.settle()
	w.rename(w.nodes[inO1], 2)
	w.settle()
	for range 3 {
		w.write(w.nodes[inO1])
		w.settle()
		w.write(w.nodes[inO2])
		w.settle()
	}
	w.review5fEnds(inA, func(in origintxn.RecoverInput, _ *origintxn.Recovered) {
		see(w, in, in)
		see(w, w.copied(in, true, w.nodes[inO2].launch.Node), in)
	})
}

// Whoever gets the evidence of a takeover finds what the takeover found, from the first baseline
// and from every start in it.
func TestTheEvidenceOfATakeoverIsHandedOn(t *testing.T) {
	takeoverWorld(t, func(w *crashWorld, in, whole origintxn.RecoverInput) {
		again := func(name string, in origintxn.RecoverInput) {
			t.Helper()
			want, err := origintxn.Recover(in)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			got, err := handedOn(t, in).Evidence(in.Start)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			got.OwnWrites, got.OthersWrites = in.OwnWrites, in.OthersWrites
			r, err := origintxn.Recover(got)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			sameRecovery(t, name, r, want)
		}
		again("from the baseline", in)
		for at := range in.Predecessors {
			_, start := w.middle(whole, at)
			from := in
			from.Start = start
			again("from a start", from)
			got := handedOn(t, from)
			if _, err := got.Evidence(nil); !errors.Is(err, origintxn.ErrContradiction) {
				t.Errorf("without its start: %v", err)
			}
			if _, err := handedOn(t, in).Evidence(start); !errors.Is(err, origintxn.ErrContradiction) {
				t.Errorf("with a start that it did not begin at: %v", err)
			}
		}
	})
}

// split takes the frames of the authority that runs out of running, as each node has them on its
// own disk. The rest is what was handed on.
func splitRunning(t *testing.T, running origintxn.RecoverInput) (before origintxn.RecoverInput, own []origintxn.Journal) {
	t.Helper()
	before = running
	before.Journals = nil
	for _, j := range running.Journals {
		x, y := origintxn.Journal{Node: j.Node}, origintxn.Journal{Node: j.Node}
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			if ref.Stream.Epoch == running.Successor.Volumes[0].Epoch {
				y.Frames = append(y.Frames, raw)
			} else {
				x.Frames = append(x.Frames, raw)
			}
		}
		before.Journals, own = append(before.Journals, x), append(own, y)
	}
	return before, own
}

// A node that did not lead the takeover proves a checkpoint of the authority that runs: from what
// was handed on and its own journals of that authority, and also behind a start inside of it.
func TestAPrefixFromHandedOnEvidence(t *testing.T) {
	ran := false
	takeoverWorld(t, func(w *crashWorld, in, whole origintxn.RecoverInput) {
		if len(in.Journals) != len(whole.Journals) {
			return // of the authority that runs nobody has sealed a copy
		}
		ran = true
		running := runningEvidence(t, in, 1)
		before, own := splitRunning(t, running)
		taken := handedOn(t, before)
		p, start := w.middle(in, 1)
		want, err := origintxn.RecoverPrefix(running, p)
		if err != nil {
			t.Fatal(err)
		}
		prefix := func(own []origintxn.Journal, start *origintxn.Start, p origintxn.Prefix) (*origintxn.Recovered, error) {
			x, err := taken.Running(own, start)
			if err != nil {
				return nil, err
			}
			x.OwnWrites, x.OthersWrites = true, true
			return origintxn.RecoverPrefix(x, p)
		}
		got, err := prefix(own, nil, p)
		if err != nil {
			t.Fatal(err)
		}
		a, errA := got.StartFacts(p.Cut, startImages)
		b, errB := want.StartFacts(p.Cut, startImages)
		if errA != nil || errB != nil || !reflect.DeepEqual(a, b) {
			t.Fatalf("another start: %v %v", errA, errB)
		}
		if !sameFacts(t, start, a) {
			t.Fatal("another digest than the start that was made from all")
		}

		behind := 0
		for k := p.Cut.Slot.Serial + 1; ; k++ {
			q, ok := review6bAt(t, running, k)
			if !ok {
				break
			}
			whole, err := review6bWhole(t, running, q)
			if err != nil {
				continue
			}
			r, err := prefix(own, start, from(q, start))
			if err != nil {
				t.Fatalf("slot %d behind the start: %v", k, err)
			}
			facts, err := r.StartFacts(q.Cut, startImages)
			if err != nil || !sameFacts(t, whole, facts) {
				t.Fatalf("slot %d behind the start: other facts, %v", k, err)
			}
			behind++
		}
		if behind == 0 {
			t.Fatal("no place behind the start")
		}

		foreign := slices.Clone(own)
		foreign[0].Frames = slices.Concat(before.Journals[0].Frames[:1], own[0].Frames)
		for name, c := range map[string]struct {
			own  []origintxn.Journal
			want error
			text string
		}{
			"a frame of an authority before from the own disk": {foreign, origintxn.ErrContradiction, "a frame of an authority before"},
			"no journal of one admitted node":                  {own[1:], origintxn.ErrWaiting, "under the authority that runs"},
			"a journal twice":                                  {slices.Concat(own, own), origintxn.ErrContradiction, "two frames"},
		} {
			if _, err := prefix(c.own, nil, p); !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.text) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if _, err := origintxn.TakeoverOf(running); !errors.Is(err, origintxn.ErrContradiction) || !strings.Contains(err.Error(), "a frame of the successor") {
			t.Errorf("evidence with frames of the successor: %v", err)
		}
	})
	if !ran {
		t.Fatal("no whole evidence")
	}
}
