package book

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// Durable counts the records up to the first one that is not in the file: one
// whose save failed, one that never came, or another record at its position. A
// save that failed is tried again, and a restart finds what the stream holds.
func TestDurable(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	first := write(t, r, requested())
	want := func(why string, n int, refs ...record.NormalRef) {
		t.Helper()
		if got := a.book.Durable(t.Context(), refs); got != n {
			t.Fatalf("%s: %d durable, want %d", why, got, n)
		}
	}
	want("no records", 0)
	want("saved", 1, first)

	log := a.book.log
	broken, err := barrier.OpenLog(t.Context(), a.sim, "elsewhere.log", record.OriginStream{Origin: id(9)}) // refuses A as creator
	if err != nil {
		t.Fatal(err)
	}
	a.book.log = broken
	end := requested()
	end.Phase, end.Previous, end.Reason = record.SnapshotAborted, &first, 4
	second := write(t, r, end)
	want("the save failed", 1, first, second)
	want("the save failed, asked for it alone", 0, second)
	a.book.log = log
	want("the file works again", 2, first, second)

	other := second
	other.SHA256[0] ^= 1
	want("another record there", 1, first, other, second)
	a.crash()
	want("after a crash", 2, first, second)
}

// A crash while the file fails loses what only the memory had. The scan takes
// it from the stream, and only then does it count.
func TestDurableAfterCrashBeforeTheSave(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	join(t, a, b)
	frame, err := a.place(t.Context(), set, requested()) // the book never hears of it
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(frame)
	if err != nil {
		t.Fatal(err)
	}
	if n := a.book.Durable(t.Context(), []record.NormalRef{ref}); n != 0 {
		t.Fatal("a record that the book does not know is durable in it")
	}
	a.crash()
	if n := a.book.Durable(t.Context(), []record.NormalRef{ref}); n != 1 {
		t.Fatal("the scan did not save the record")
	}
}

// A record whose write is in doubt is not durable before the stream says so.
func TestDurableInDoubt(t *testing.T) {
	for _, placed := range []bool{false, true} {
		a, b := newNode(t, 1), newNode(t, 2)
		r, l := join(t, a, b)
		l.noPlace, l.placed = true, placed
		next := a.next
		if _, err := try(t, r, requested()); err == nil {
			t.Fatal("an uncertain write succeeded")
		}
		a.next = next
		frame, err := a.frame(set, requested())
		if err != nil {
			t.Fatal(err)
		}
		ref, err := record.NormalReference(frame)
		if err != nil {
			t.Fatal(err)
		}
		if n := a.book.Durable(t.Context(), []record.NormalRef{ref}); n != 0 {
			t.Fatalf("placed %v: a record without a confirmed write counts", placed)
		}
	}
}
