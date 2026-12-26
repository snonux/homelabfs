package book

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

type reviewBookWriteFailure struct{ *vfs.Simulator }

type reviewBookFile struct{ vfs.File }

var errReviewBookWrite = errors.New("review: cannot append to the book")

func (d reviewBookWriteFailure) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.Simulator.Open(ctx, name, flag, mode)
	if err != nil || name != "records.log" {
		return f, err
	}
	return reviewBookFile{f}, nil
}

func (reviewBookFile) WriteAt(context.Context, []byte, int64) (int, error) {
	return 0, errReviewBookWrite
}

// Keep the warning unwritable across two separate opens. The second open
// must still find a reason to warn even though the book can be truncated.
func TestReviewHistoryRepeatedRefusal(t *testing.T) {
	for _, mode := range []string{"book", "note", "mend"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			a, b := newNode(t, 1), newNode(t, 2)
			r, _ := join(t, a, b)
			ref := write(t, r, requested())
			settle(t, r)
			if a.book.Durable(ctx, []record.NormalRef{ref}) != 1 {
				t.Fatal("missing note")
			}
			n := a
			if mode == "book" {
				n = b
			}
			closeHistory(t, n)
			switch mode {
			case "book":
				harmBook(t, b, "last entry", nil)
			case "note":
				harmNote(t, a, "last byte")
			case "mend":
				unlinkStream(t, a, a.stream)
				harmNote(t, a, "gone")
			}
			for range 2 {
				reviewRefuseWarning(t, n, mode)
			}
			openHistory(t, n)
			if !errors.Is(n.book.LocalPinHistoryError(), ErrPinDoubt) {
				t.Fatal("no warning after successful open")
			}
			closeHistory(t, n)
			openHistory(t, n)
			if !errors.Is(n.book.LocalPinHistoryError(), ErrPinDoubt) {
				t.Fatal("no warning after clean reopen")
			}
			closeHistory(t, n)
		})
	}
}

func reviewRefuseWarning(t *testing.T, n *node, mode string) {
	t.Helper()
	ctx := t.Context()
	d := reviewBookWriteFailure{n.sim}
	book, err := Open(ctx, d, "records.log", n.launch(), cluster, volume)
	if err != nil {
		t.Fatal(err)
	}
	if err := book.ScanWithPinHistory(ctx, n.sim, id(0x7f)); !errors.Is(err, errReviewBookWrite) {
		t.Fatalf("scan did not try to record doubt: %v", err)
	}
	if !errors.Is(book.LocalPinHistoryError(), ErrPinDoubt) {
		t.Fatal("gave credit to the failed scan")
	}
	if err := book.Close(); err != nil {
		t.Fatal(err)
	}
	if mode == "book" {
		if _, err := n.sim.Stat(ctx, "records.log.pin-doubt"); err != nil {
			t.Fatal("missing fallback warning", err)
		}
	}
	if mode == "mend" {
		if _, err := n.sim.Stat(ctx, book.letGoName()); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("note repair began before a durable warning", err)
		}
	}
}
