package book

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Missing let-go entries become apparent only after comparing the book
// with the whole stream inventory. Mending the note erases that evidence.
func TestReviewHistoryBeforeMendingNote(t *testing.T) {
	ctx := t.Context()
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	ref := write(t, r, requested())
	settle(t, r)
	if a.book.Durable(ctx, []record.NormalRef{ref}) != 1 {
		t.Fatal("expected to have recorded one release")
	}
	closeHistory(t, a)
	unlinkStream(t, a, a.stream)
	if err := a.sim.Rename(ctx, a.book.letGoName(), "note.saved"); err != nil {
		t.Fatal(err)
	}
	if err := a.sim.SyncDir(ctx, "."); err != nil {
		t.Fatal(err)
	}
	openHistory(t, a)
	if a.book.NoteFault() == nil || !a.book.letGo[ref.SHA256] {
		t.Fatal("test needs a missing entry that the scan restored")
	}
	if !errors.Is(a.book.LocalPinHistoryError(), ErrPinDoubt) {
		t.Errorf("no warning after repair: %v", a.book.NoteFault())
	}
	closeHistory(t, a)
	openHistory(t, a)
	if !errors.Is(a.book.LocalPinHistoryError(), ErrPinDoubt) {
		t.Errorf("no warning on reopen, note fault now %v", a.book.NoteFault())
	}
}

// B has no stream of its own to recover from. It had one of A's records
// before its last book entry was damaged. The first warning cannot be
// written. Closing the failed scan and opening again must not give an all
// clear merely because replay already dropped the damaged entry.
func TestReviewHistoryFailedWarningAfterDroppedTail(t *testing.T) {
	ctx := t.Context()
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	write(t, r, requested())
	settle(t, r)
	if len(b.book.items) != 1 {
		t.Fatal("need the partner's record")
	}
	closeHistory(t, b)
	harmBook(t, b, "last entry", nil)
	disk := &stepDisk{Simulator: b.sim}
	book, err := Open(ctx, disk, "records.log", b.launch(), cluster, volume)
	if err != nil {
		t.Fatal(err)
	}
	if len(book.items) != 0 {
		t.Fatal("expected the damaged record to be absent")
	}
	disk.at = disk.n + 1
	if err := book.ScanWithPinHistory(ctx, b.sim, b.stream.Journal); err == nil {
		t.Fatal("expected the injected write error")
	}
	if !errors.Is(book.LocalPinHistoryError(), ErrPinDoubt) {
		t.Fatal("no doubt after failed scan")
	}
	if err := book.Close(); err != nil {
		t.Fatal(err)
	}
	openHistory(t, b)
	if !errors.Is(b.book.LocalPinHistoryError(), ErrPinDoubt) {
		t.Errorf("warning disappeared on reopen with %d records and %d dropped bytes", len(b.book.items), b.book.log.Dropped())
	}
}

// Keep A's stream intact so a missing note entry alone cannot be
// reconstructed from the difference between the book and that stream.
func TestReviewHistoryFailedWarningAfterDroppedNote(t *testing.T) {
	ctx := t.Context()
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	ref := write(t, r, requested())
	if a.book.Durable(ctx, []record.NormalRef{ref}) != 1 {
		t.Fatal("expected to have recorded one release")
	}
	closeHistory(t, a)
	harmNote(t, a, "last byte")
	disk := &stepDisk{Simulator: a.sim}
	book, err := Open(ctx, disk, "records.log", a.launch(), cluster, volume)
	if err != nil {
		t.Fatal(err)
	}
	disk.at = disk.n + 1
	if err := book.ScanWithPinHistory(ctx, a.sim, id(0x7f)); err == nil {
		t.Fatal("expected the injected write error")
	}
	if !errors.Is(book.LocalPinHistoryError(), ErrPinDoubt) {
		t.Fatal("no doubt after failed scan")
	}
	if err := book.Close(); err != nil {
		t.Fatal(err)
	}
	openHistory(t, a)
	if !errors.Is(a.book.LocalPinHistoryError(), ErrPinDoubt) {
		t.Errorf("warning disappeared on reopen with %d records and note fault %v", len(a.book.items), a.book.NoteFault())
	}
}
