package rollback

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/loss"
	"git.buetow.org/homelabfs/internal/recovery/nextview/nextviewtest"
)

// top states slot of the authority h at directory i.
func (w *world) top(i int, h record.Hash, slot uint64) {
	s := &w.old[i].statement
	s.Slots = append(slices.Clone(s.Slots), StatedSlot{h, slot})
}

func (w *world) lost(in PlanInput) Summary {
	w.t.Helper()
	return must[Summary](w.t)(Summarize(must[Planned](w.t)(MakePlan(w.t.Context(), w.etcd, in))))
}

// Each authority counts its slots from 1. What is lost is the sum of what each gave out behind the set, and nothing of what the set has.
func TestTheSlotsOfEachAuthorityAreCounted(t *testing.T) {
	taken := func(t *testing.T) (w *world, first, second record.NormalAuthority) {
		w = newWorld(t)
		b, c := w.set.OwnerPartner, record.Launch{Node: id(4), Incarnation: id(33)}
		first = w.takes(71, w.set, b, c, 0, 1, 2)
		second = w.takes(72, first, c, b, 1, 2)
		w.top(1, hashOf(t, first), 4)
		w.top(2, hashOf(t, first), 30)
		w.top(2, hashOf(t, second), 2)
		return w, first, second
	}
	t.Run("a set of the first one", func(t *testing.T) {
		w, first, second := taken(t)
		s := w.lost(w.input(id(60)))
		want := []Top{{hashOf(t, w.set), 12, 12 - cutSlot}, {hashOf(t, first), 30, 30}, {hashOf(t, second), 2, 2}}
		slices.SortFunc(want, func(a, b Top) int { return slices.Compare(a.Authority[:], b.Authority[:]) })
		if s.Slots != 12-cutSlot+30+2 || !slices.Equal(s.Tops, want) {
			t.Fatalf("%d, %+v", s.Slots, s.Tops)
		}
	})
	t.Run("a set of the second one", func(t *testing.T) {
		w, first, _ := taken(t)
		before := hashOf(t, w.set)
		w.set, w.view = first, nextviewtest.View(t, first, 9)
		_, cut := w.view.Through()
		w.checked.Cut.Selected, w.checked.View = *cut, w.view.Digest()
		if s := w.lost(w.input(id(60))); s.Slots != 30-9+2 {
			t.Fatalf("%d, %+v", s.Slots, s.Tops)
		}
		for _, d := range w.old { // nobody knows what came before: then it counts, and needs a word
			d.statement.Kept = nil
		}
		in := w.input(id(60))
		in.Served = []record.Hash{before}
		if s := w.lost(in); s.Slots != 12+30-9+2 {
			t.Fatalf("without the kept activation: %d, %+v", s.Slots, s.Tops)
		}
	})
	t.Run("one that etcd does not know", func(t *testing.T) {
		w := newWorld(t)
		other := w.takenOver(2)
		w.old[2].statement.Authorities = append(w.old[2].statement.Authorities, bytesOf(t, other))
		w.top(2, hashOf(t, other), 5)
		in := w.input(id(60))
		_, err := MakePlan(t.Context(), w.etcd, in)
		if !errors.Is(err, fsapi.Stale) || !strings.Contains(err.Error(), hexOf(hashOf(t, other))) {
			t.Fatal(err)
		}
		in.Served = []record.Hash{hashOf(t, other)}
		if s := w.lost(in); s.Slots != 12-cutSlot+5 {
			t.Fatalf("%d, %+v", s.Slots, s.Tops)
		}
	})
	t.Run("one that no statement has", func(t *testing.T) {
		w := newWorld(t)
		w.top(2, record.Hash{0x99}, 5)
		_, err := MakePlan(t.Context(), w.etcd, w.input(id(60)))
		wants(t, "its slots", err, fsapi.NotFound)
	})
}

// The rollback is committed and the volume never forms: A is lost first, and the two others take it over. Only the successor served, and no
// directory has a committed.json. Beginning again needs a word for it.
func TestASuccessorOfARestoredAuthorityNeedsAWord(t *testing.T) {
	for _, slot := range []uint64{0, 20} { // etcd's word is enough
		w := newWorld(t)
		a := w.approved(w.in)
		if _, err := w.ends(a, nil); err != nil {
			t.Fatal(err)
		}
		began := must[*bound](t)(bind(a.Plan, a.Terms, a.View)).next
		w.abandons()
		next := w.takes(73, began, record.Launch{Node: id(3), Incarnation: id(42)}, record.Launch{Node: id(4), Incarnation: id(43)}, 4, 5)
		h := hashOf(t, next)
		if slot > 0 {
			w.top(4, h, slot)
		}
		w.dir += "-2"
		in := w.input(id(62), id(60))
		_, err := MakePlan(t.Context(), w.etcd, in)
		if !errors.Is(err, fsapi.Stale) || !strings.Contains(err.Error(), hexOf(h)) || strings.Contains(err.Error(), hexOf(hashOf(t, began))) {
			t.Fatalf("slot %d: %v", slot, err)
		}
		in.Served = []record.Hash{h}
		if s := w.lost(in); s.Slots != 12-cutSlot+slot {
			t.Fatalf("%d, %+v", s.Slots, s.Tops)
		}
		b := w.approved(in)
		if _, err := w.ends(b, nil); err != nil {
			t.Fatal(err)
		}
		w.over(b)
	}
	// Without a takeover it never served, and needs none. If it granted a slot it formed, whoever knows of it.
	w := newWorld(t)
	a := w.approved(w.in)
	if _, err := w.ends(a, nil); err != nil {
		t.Fatal(err)
	}
	h := must[*bound](t)(bind(a.Plan, a.Terms, a.View)).hash
	w.abandons()
	if s := w.lost(w.input(id(62), id(60))); s.Slots != 12-cutSlot {
		t.Fatalf("%+v", s)
	}
	w.top(5, h, 1)
	_, err := MakePlan(t.Context(), w.etcd, w.input(id(62), id(60)))
	wants(t, "a slot and no committed.json", err, fsapi.Stale)
}

// A copy says that its writer had a journal. The statement of the writer has to have it, or its journals are not whole.
func TestAJournalThatItsWriterDoesNotHave(t *testing.T) {
	w := newWorld(t)
	w.old[0].statement.Streams = nil
	_, err := MakePlan(t.Context(), w.etcd, w.input(id(60)))
	wants(t, "gone", err, fsapi.Stale)
	w.old[0].statement.Cleared = []record.Hash{{0x99}}
	_, err = MakePlan(t.Context(), w.etcd, w.input(id(60)))
	wants(t, "gone with those of another authority", err, fsapi.Stale)
	w.old[0].statement.Cleared = []record.Hash{hashOf(t, w.set)}
	if _, err := MakePlan(t.Context(), w.etcd, w.input(id(60))); err != nil {
		t.Errorf("removed behind a start: %v", err)
	}
	w = newWorld(t) // B and C begin their copy with the record of a rollback before A has written it
	for _, i := range []int{1, 2} {
		s := &w.old[i].statement
		s.Streams = slices.Clone(s.Streams)
		s.Streams[0].Last = &record.NormalRef{Stream: s.Streams[0].Stream, Sequence: 2, Creator: w.set.Sequencer, Kind: record.NormalLossRecoveryKind, SHA256: record.Hash{2}}
	}
	w.old[0].statement.Streams = nil
	if _, err := MakePlan(t.Context(), w.etcd, w.input(id(60))); err != nil {
		t.Errorf("the record of a rollback: %v", err)
	}
}

// The record of the loss takes 4096 entries of a kind. A plan with more is refused before L2, and journals that lose nothing are not among them.
func TestARecordThatCannotBeWritten(t *testing.T) {
	w := newWorld(t)
	p := must[Planned](t)(MakePlan(t.Context(), w.etcd, w.in))
	b := must[*bound](t)(bind(p.Plan, p.Terms, w.view))
	if err := b.writable(); err != nil {
		t.Fatal(err)
	}
	one := b.plan.Preserve[0]
	for i := range record.MaxArray {
		one.Stream.Journal = record.UUID{0: 3, 1: byte(i >> 8), 2: byte(i), 6: 0x40, 8: 0x80, 15: 1}
		last := *one.Last
		last.Stream = one.Stream
		x := one
		x.Last = &last
		b.plan.Preserve = append(b.plan.Preserve, x)
	}
	wants(t, "too many copies", b.writable(), fsapi.Unsupported)

	w = newWorld(t)
	for _, d := range w.old {
		empty := d.statement.Streams[0]
		empty.Stream.Journal, empty.Last = id(90), nil
		d.statement.Streams = append(slices.Clone(d.statement.Streams), empty)
	}
	plan := must[loss.Plan](t)(loss.DecodePlan(must[Planned](t)(MakePlan(t.Context(), w.etcd, w.input(id(60)))).Plan))
	if len(plan.Preserve) != 3 {
		t.Errorf("%d copies, and three have something that is left out", len(plan.Preserve))
	}
}
