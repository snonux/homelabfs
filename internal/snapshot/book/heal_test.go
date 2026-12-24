package book

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The cures of the hb5 review: a partner whose book lost records (F1), a note that is
// mended (F3), and what a fetch costs (F4).

// lostPartner is b, whose book lost two records that its stream let go, and a, which has
// the first of them, or both.
func lostPartner(t *testing.T, both bool) (a, b *node, refs []record.NormalRef) {
	t.Helper()
	a, b = newNode(t, 1), newNode(t, 2)
	r, _ := join(t, b, a)
	refs = append(refs, write(t, r, requested()))
	settle(t, r)
	refs = append(refs, write(t, r, abortOf(refs[0])))
	if both {
		settle(t, r)
	}
	if b.book.Durable(t.Context(), refs) != 2 {
		t.Fatal("not durable")
	}
	unlinkStream(t, b, b.stream)
	harmBook(t, b, "gone", nil)
	b.crash()
	return a, b, refs
}

// states records what B answers, and what its book lacked right after it.
type states struct {
	*link
	t    *testing.T
	seen []uint8
}

func (s *states) Ask(ctx context.Context, ask record.SnapshotAsk) (record.SnapshotAnswer, error) {
	a, err := s.link.Ask(ctx, ask)
	if err != nil {
		return a, err
	}
	s.seen = append(s.seen, a.State)
	if (a.State == record.SnapshotOK || a.State == record.SnapshotEnd) && len(s.b.book.lacks) > 0 {
		s.t.Errorf("B confirms operation %d while its book lacks %d records", ask.Op, len(s.b.book.lacks))
	}
	return a, nil
}

func (s *states) join(ctx context.Context) (*Records, error) {
	s.auth = authorityOf(s.a, s.b)
	return s.a.book.Join(ctx, s, s.auth)
}

// B says OK only once A's items made it whole.
func TestHealedPartnerConfirmsOnlyWhenWhole(t *testing.T) {
	a, b, refs := lostPartner(t, true)
	l := &states{link: &link{a: a, b: b}, t: t}
	records, err := l.join(t.Context())
	if err != nil || len(records.Entries()) != 2 {
		t.Fatalf("%v", err)
	}
	if l.seen[0] != record.SnapshotLost || l.seen[1] != record.SnapshotLost || l.seen[2] != record.SnapshotOK {
		t.Fatalf("answers %v", l.seen)
	}
	b.crash()
	if es, err := b.book.Entries(t.Context()); err != nil || len(es) != 2 || es[1].Ref != refs[1] {
		t.Fatalf("%d, %v", len(es), err)
	}
}

// What A does not have either stays missing: both say so, nothing opens, and B neither
// decides nor lets anything go, however often A tries.
func TestPartnerThatStaysLostKeepsClosed(t *testing.T) {
	a, b, refs := lostPartner(t, false)
	l := &states{link: &link{a: a, b: b}, t: t}
	for range 3 {
		if _, err := l.join(t.Context()); !errors.Is(err, ErrMissing) {
			t.Fatalf("a service opens, or A does not say why: %v", err)
		}
		if _, err := b.book.Entries(t.Context()); !errors.Is(err, ErrMissing) {
			t.Fatalf("B: %v", err)
		}
	}
	if len(b.book.items) != 1 {
		t.Fatalf("%d items: B did not take what A has", len(b.book.items))
	}
	if n := b.book.Durable(t.Context(), refs[:1]); n != 0 {
		t.Fatalf("a book that lost records lets %d go", n)
	}
	i := endDecision(t, uint64(l.auth.Volumes[0].Epoch), encodeEnd(t, abortOf(refs[0])))
	answer, err := l.Ask(t.Context(), record.SnapshotAsk{Op: record.SnapshotDecide, Body: i.body})
	if err != nil || answer.State != record.SnapshotLost || len(b.book.known) != 0 {
		t.Fatalf("B decides: %+v, %v", answer, err)
	}
	// The other way out stays: the node that has the rest.
	if _, err := (&link{a: b, b: a}).join(t.Context()); !errors.Is(err, ErrMissing) {
		t.Fatalf("B as the sequencer: %v", err)
	}
}

func encodeEnd(t *testing.T, end record.SnapshotBarrier) []byte {
	t.Helper()
	b, err := record.EncodeSnapshotPayload(end)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The answer to each ask in turn is lost, and B's power is cut. The next try gets on.
func TestHealingIsCutAnywhere(t *testing.T) {
	cut := 0
	for at := 1; at < 9; at++ {
		t.Run(fmt.Sprint(at), func(t *testing.T) {
			a, b, _ := lostPartner(t, true)
			n := 0
			l := &states{link: &link{a: a, b: b, lose: func(record.SnapshotAsk) bool { n++; return n == at }}, t: t}
			if _, err := l.join(t.Context()); err != nil {
				cut++
				b.crash()
				l.lose = nil
				if records, err := l.join(t.Context()); err != nil || len(records.Entries()) != 2 {
					t.Fatalf("the next try: %v", err)
				}
			}
		})
	}
	if cut < 6 {
		t.Fatalf("%d cuts: this shows little", cut)
	}
}

// While the note cannot be mended the node goes on, says so, and lets nothing go. The
// next question mends it.
func TestNoteThatCannotBeMendedLetsNothingGo(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	first := write(t, r, requested())
	if a.book.Durable(t.Context(), []record.NormalRef{first}) != 1 {
		t.Fatal("not durable")
	}
	unlinkStream(t, a, a.stream)
	harmNote(t, a, "gone")
	a.crash()
	harmNote(t, a, "gone")
	// The same start on a disk that takes no note.
	disk := &failingNotes{Simulator: a.sim, bad: true}
	old := a.book
	book, err := Open(t.Context(), disk, "records.log", old.self, cluster, volume)
	if err != nil {
		t.Fatal(err)
	}
	if err := book.Scan(t.Context(), disk, a.stream.Journal); err != nil {
		t.Fatalf("the start is refused: %v", err)
	}
	if err := book.NoteFault(); err == nil || len(book.renote) != 1 {
		t.Fatalf("not told: %v", err)
	}
	if n := book.Durable(t.Context(), []record.NormalRef{first}); n != 0 {
		t.Fatalf("%d let go without a note", n)
	}
	disk.bad = false
	if n := book.Durable(t.Context(), []record.NormalRef{first}); n != 1 || len(book.renote) != 0 || !book.letGo[first.SHA256] {
		t.Fatalf("%d, %d left", n, len(book.renote))
	}
}

// Records that a stream still has, or that another node wrote, are not noted: a sound
// start says nothing and writes no file.
func TestSoundStartNotesNothing(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	write(t, r, requested())
	settle(t, r)
	for _, v := range []*node{a, b} {
		v.crash()
		if v.book.NoteFault() != nil || v.book.letGoLog != nil || len(v.book.items) != 1 {
			t.Fatalf("node %d: %v, %d items", v.n, v.book.NoteFault(), len(v.book.items))
		}
	}
}

// A fetch asks whether the book is whole without a look at each record.
func TestFetchDoesNotCompareEveryRecord(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	first := write(t, r, requested())
	if a.book.Durable(t.Context(), []record.NormalRef{first}) != 1 {
		t.Fatal("not durable")
	}
	a.crash()
	if len(a.book.letGo) != 1 {
		t.Fatal("nothing was let go")
	}
	if n := testing.AllocsPerRun(10, func() {
		if a.book.lostLocked() != nil {
			t.Error("lost")
		}
	}); n != 0 {
		t.Fatalf("%v allocations: it compares again", n)
	}
}
