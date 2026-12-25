package origintxn

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The tests of this file are the steps of the second review of the resume part.

// A memory holder that restarted has a new launch and empty RAM. It never was
// the authority's holder, so its empty copy proves nothing.
func TestSealOfALaunchThatIsNoHolderProvesNothing(t *testing.T) {
	w := ended(t, scenarios[1])
	again := record.Launch{Node: w.a.OwnerPartner.Node, Incarnation: id(0xee)}
	for name, l := range map[string]record.Launch{"B again": again, "A again": {Node: w.a.Sequencer.Node, Incarnation: id(0xef)}, "another node": w.lw} {
		m := NewMemory(NewStreams(l, w.journals), w.a)
		if frames, err := m.Seal(); !errors.Is(err, ErrLost) || frames != nil {
			t.Errorf("%s: %d frames, %v", name, len(frames), err)
		}
	}
	for name, l := range map[string]record.Launch{"A": w.a.Sequencer, "B": w.a.OwnerPartner} {
		if _, err := NewMemory(NewStreams(l, w.journals), w.a).Seal(); err != nil {
			t.Errorf("%s, a holder: %v", name, err)
		}
	}
}

// The same copy handed to Recover all the same, for every length of A's journal.
func TestRecoverRefusesACopyThatIsNotTheHolders(t *testing.T) {
	t.Parallel()
	w := ended(t, scenarios[1])
	in := w.input(w.next(w.la, w.lb))
	at := slices.IndexFunc(in.Equivalents, func(e Equivalent) bool { return e.Missing == w.la.Node })
	honest, whole := in.Equivalents[at], journalOf(t, in, w.la.Node).Frames
	restarted := record.Launch{Node: honest.Holder.Node, Incarnation: id(0xee)}
	refused := 0
	for lost := range len(whole) + 1 {
		j := journalOf(t, in, w.la.Node)
		j.Frames = whole[:len(whole)-lost]
		for name, holder := range map[string]record.Launch{"a restarted B": restarted, "nobody": {}, "A itself": w.a.Sequencer} {
			for _, frames := range [][][]byte{nil, honest.Frames} {
				in.Equivalents[at] = Equivalent{Authority: honest.Authority, Holder: holder, Missing: honest.Missing, Frames: frames}
				if _, err := Recover(in); !errors.Is(err, ErrWaiting) {
					t.Fatalf("%d frames lost, a copy of %d frames from %s: %v, want waiting", lost, len(frames), name, err)
				}
			}
		}
		// Under the holder's own name a result that is left shows the hole.
		in.Equivalents[at] = Equivalent{Authority: honest.Authority, Holder: honest.Holder, Missing: honest.Missing}
		_, err := Recover(in)
		if resulted(t, j.Frames) {
			refused++
			if !errors.Is(err, ErrWaiting) {
				t.Fatalf("%d frames lost, an empty copy: %v, want waiting", lost, err)
			}
		}
		in.Equivalents[at] = honest
		if r, err := Recover(in); err != nil || w.kept(r) != nil {
			t.Fatalf("%d frames lost, the honest copy: %v", lost, err)
		}
	}
	if refused < len(whole)/2 {
		t.Fatalf("only %d of %d lengths had a result", refused, len(whole))
	}
}

func resulted(t testing.TB, frames [][]byte) bool {
	t.Helper()
	return slices.ContainsFunc(frames, func(raw []byte) bool {
		d, err := decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		_, ok := d.rec.Payload.(record.NormalResult)
		return ok
	})
}

// Each single choice that has a result has to be in the copy, also when the
// journal has it.
func TestRecoverRefusesACopyWithoutTheChoiceOfAResult(t *testing.T) {
	w := ended(t, scenarios[1])
	in := w.input(w.next(w.la, w.lb))
	at := slices.IndexFunc(in.Equivalents, func(e Equivalent) bool { return e.Missing == w.la.Node })
	full, choices := in.Equivalents[at].Frames, 0
	for i, raw := range full {
		d, err := decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := d.rec.Payload.(record.OriginChoice); !ok {
			continue
		}
		choices++
		in.Equivalents[at].Frames = slices.Concat(full[:i], full[i+1:])
		if _, err := Recover(in); !errors.Is(err, ErrWaiting) {
			t.Fatalf("without the choice at %d: %v, want waiting", i, err)
		}
	}
	if choices < 20 {
		t.Fatalf("only %d choices", choices)
	}
}

// Gone and a copy count for exactly the launch and the authority they name.
func TestRecoverCountsEvidenceForItsOwnAuthorityOnly(t *testing.T) {
	w := ended(t, scenarios[1])
	if err := w.recover(w.la, w.lb); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.crash(w.la)
	in := w.input(w.next(w.la, w.lc))
	if r, err := Recover(in); err != nil || w.kept(r) != nil {
		t.Fatal(err)
	}
	for i, a := range in.Predecessors {
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			t.Fatal(err)
		}
		less := in
		less.Equivalents = slices.DeleteFunc(slices.Clone(in.Equivalents), func(e Equivalent) bool { return e.Authority == hash && e.Missing == w.la.Node })
		if len(less.Equivalents) != len(in.Equivalents)-1 {
			t.Fatalf("authority %d: %d of %d copies", i, len(less.Equivalents), len(in.Equivalents))
		}
		less.Gone = append(slices.Clone(in.Gone), record.Launch{Node: a.OwnerPartner.Node, Incarnation: id(0xee)})
		if _, err := Recover(less); !errors.Is(err, ErrWaiting) {
			t.Errorf("authority %d, another launch of B is gone: %v, want waiting", i, err)
		}
	}
}

// The copies that a recovery hands on carry its whole history: with them alone
// a later recovery reads the same one, at every point where A can die.
func TestTheKeptCopiesCarryTheWholeHistory(t *testing.T) {
	t.Parallel()
	probe := scenarios[1].begin(t)
	more := 0
	for _, at := range probe.states(probe.choices) {
		w := scenarios[1].begin(t)
		w.advance(at)
		w.crash(w.la)
		in := w.input(w.next(w.la, w.lb))
		first, err := Recover(in)
		if err != nil {
			t.Fatalf("message %d: %v", at, err)
		}
		for i, e := range first.Volatile() {
			if e.Holder != in.Equivalents[i].Holder || len(e.Frames) < len(in.Equivalents[i].Frames) {
				t.Fatalf("message %d: copy %d became %d frames of %v", at, i, len(e.Frames), e.Holder)
			}
			more += len(e.Frames) - len(in.Equivalents[i].Frames)
		}
		later := in
		later.Equivalents = first.Volatile()
		later.Journals = slices.DeleteFunc(slices.Clone(in.Journals), func(j Journal) bool { return j.Node == w.la.Node })
		second, err := Recover(later)
		if err != nil {
			t.Fatalf("message %d, A's disk is lost later: %v", at, err)
		}
		if first.baseline != second.baseline || len(first.transactions) != len(second.transactions) {
			t.Fatalf("message %d: another history without A's disk", at)
		}
	}
	if more == 0 {
		t.Fatal("no journal was ahead of its copy")
	}
}
