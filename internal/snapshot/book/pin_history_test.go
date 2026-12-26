package book

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

func openHistory(t *testing.T, n *node) {
	t.Helper()
	ctx := t.Context()
	n.life++
	n.stream.Journal = id(0x80 + n.n*8 + n.life)
	b, err := Open(ctx, n.sim, "records.log", n.launch(), cluster, volume)
	if err != nil {
		t.Fatal(err)
	}
	n.book = b
	if err := b.ScanWithPinHistory(ctx, n.sim, n.stream.Journal); err != nil {
		t.Fatal(err)
	}
}

func closeHistory(t *testing.T, n *node) {
	t.Helper()
	if err := n.book.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPinHistoryOutlastsPartnerRepair(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, b, a)
	ref := write(t, r, requested())
	settle(t, r)
	if b.book.Durable(t.Context(), []record.NormalRef{ref}) != 1 {
		t.Fatal("missing note")
	}
	closeHistory(t, b)
	unlinkStream(t, b, b.stream)
	harmBook(t, b, "gone", nil)
	openHistory(t, b)
	closeHistory(t, a)
	openHistory(t, a)
	repaired, _ := join(t, a, b)
	if len(repaired.Entries()) != 1 {
		t.Fatal("did not recover the record")
	}
	for _, n := range []*node{a, b} {
		closeHistory(t, n)
		openHistory(t, n)
		es, err := n.book.Entries(t.Context())
		if err != nil || len(es) != 1 || es[0].Ref != ref {
			t.Fatalf("node %d lost the known record: %v", n.n, err)
		}
		if len(n.book.lacks) != 0 {
			t.Fatal("still missing the known record")
		}
		if !errors.Is(n.book.LocalPinHistoryError(), ErrPinDoubt) {
			t.Error("pair repair cleared the pin warning")
		}
		var marks int
		for _, e := range n.book.log.Entries() {
			if e.Kind == uint16(itemPinDoubt) {
				marks++
			}
		}
		if marks != 1 {
			t.Errorf("node %d after repair and reopen: %d warnings about possibly forgotten sets, want one", n.n, marks)
		}
	}
}

func TestPinHistoryOnlyOnInitialScan(t *testing.T) {
	n := newNode(t, 3)
	ctx := t.Context()
	if !errors.Is(n.book.LocalPinHistoryError(), ErrPinDoubt) || n.book.ScanWithPinHistory(ctx, n.sim, n.stream.Journal) == nil {
		t.Fatal("upgraded an ordinary scan without observing its repairs")
	}
	closeHistory(t, n)
	openHistory(t, n)
	if err := n.book.LocalPinHistoryError(); err != nil || len(n.book.log.Entries()) != 0 {
		t.Fatalf("new book: %v", err)
	}
	for _, body := range [][]byte{nil, make([]byte, 9), {0, 0, 0, 0, 0, 0, 0, 1}} {
		if n.book.replay(barrier.Entry{Kind: uint16(itemPinDoubt), Body: body}) == nil {
			t.Fatal("accepted malformed warning", body)
		}
	}
	ask := record.SnapshotAsk{Op: record.SnapshotStore, Item: itemPinDoubt, Body: make([]byte, 8)}
	if _, err := n.book.Answer(ctx, ask, nil); err == nil || len(n.book.log.Entries()) != 0 || n.book.LocalPinHistoryError() != nil {
		t.Fatal("accepted an external warning as a book entry", err)
	}
}

func TestPinHistoryBeforeRecoveringOwnJournal(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	ref := write(t, r, requested())
	settle(t, r)
	closeHistory(t, a)
	harmBook(t, a, "gone", nil)
	openHistory(t, a)
	log := a.book.log.Entries()
	if len(log) != 2 || log[0].Kind != uint16(itemPinDoubt) || log[1].Kind != uint16(record.SnapshotItemRecord) {
		t.Fatalf("expected a warning followed by the recovered record, found %d entries", len(log))
	}
	es, err := a.book.Entries(t.Context())
	if err != nil || len(es) != 1 || es[0].Ref != ref || a.book.countLocked() != 1 {
		t.Fatal("warning changed admission or item count", err)
	}
	closeHistory(t, a)
	openHistory(t, a)
	if !errors.Is(a.book.LocalPinHistoryError(), ErrPinDoubt) || len(a.book.log.Entries()) != 2 {
		t.Fatal("lost or repeated warning")
	}
}

func TestPinHistoryRetryBeforeAnotherEntry(t *testing.T) {
	n := newNode(t, 4)
	closeHistory(t, n)
	disk := &stepDisk{Simulator: n.sim}
	ctx := t.Context()
	b, err := Open(ctx, disk, "records.log", n.launch(), cluster, volume)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ScanWithPinHistory(ctx, n.sim, n.stream.Journal); err != nil {
		t.Fatal(err)
	}
	disk.at = disk.n + 2 // sync after writing a warning
	if err := b.notePartnerLoss(ctx); err == nil || !errors.Is(b.LocalPinHistoryError(), ErrPinDoubt) {
		t.Fatal("failed warning was forgotten", err)
	}
	if err := b.put(ctx, item{kind: itemCount}, 1); err != nil {
		t.Fatal(err)
	}
	log := b.log.Entries()
	if len(log) != 2 || log[0].Kind != uint16(itemPinDoubt) || log[1].Kind != uint16(itemCount) {
		t.Fatal("an unrelated write displaced a warning")
	}
}

// A failed scan is closed and retried. Cover failures before, during and
// after writing the warning, including when a sync took effect but failed.
func TestPinHistoryRepairIOErrors(t *testing.T) {
	for _, book := range []bool{false, true} {
		for _, done := range []bool{false, true} {
			for at := 1; at <= 10; at++ {
				checkPinRepairError(t, book, done, at)
			}
		}
	}
}

func checkPinRepairError(t *testing.T, book, done bool, at int) {
	t.Helper()
	ctx := t.Context()
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	ref := write(t, r, requested())
	settle(t, r)
	if a.book.Durable(ctx, []record.NormalRef{ref}) != 1 {
		t.Fatal("missing note")
	}
	n := a
	if book {
		n = b
	}
	closeHistory(t, n)
	if book {
		harmBook(t, b, "last entry", nil)
	} else {
		harmNote(t, a, "last byte")
	}
	disk := &stepDisk{Simulator: n.sim, done: done}
	var err error
	n.book, err = Open(ctx, disk, "records.log", n.launch(), cluster, volume)
	if err != nil {
		t.Fatal(err)
	}
	disk.at = disk.n + at
	err = n.book.ScanWithPinHistory(ctx, n.sim, id(0x7f))
	if disk.n >= disk.at && err == nil {
		t.Errorf("book %v effect %v op %d: error ignored", book, done, at)
	}
	if !errors.Is(n.book.LocalPinHistoryError(), ErrPinDoubt) {
		t.Errorf("book %v effect %v op %d: no warning on first scan", book, done, at)
	}
	closeHistory(t, n)
	openHistory(t, n)
	if !errors.Is(n.book.LocalPinHistoryError(), ErrPinDoubt) {
		t.Errorf("book %v effect %v op %d: no warning after reopen", book, done, at)
	}
}
