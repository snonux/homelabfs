package segment

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// requireEnd requires End to vouch for the last frame a reader finds.
func requireEnd(t *testing.T, w *Writer, b Backend, s Stream) {
	t.Helper()
	entries := readAll(t, b, s)
	want := entries[len(entries)-1].Reference.Position.Sequence
	if got, ok := w.End(); !ok || got != want {
		t.Fatalf("End = %d, %v; the stream ends at %d", got, ok, want)
	}
}

// TestWriterEndAfterFailure (task 0c5, review N1): once any step of a write,
// a sync or a rotation failed, End no longer vouches for the stream, although
// nothing is pending and the writer is not closed.
func TestWriterEndAfterFailure(t *testing.T) {
	for _, point := range []string{
		"before-append", "after-append", "before-sync", "after-sync",
		"before-create", "after-create", "before-rename", "after-rename",
		"before-directory-sync", "after-directory-sync",
	} {
		for _, group := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/group-%v", point, group), func(t *testing.T) {
				s := testStream(1)
				b := simulator(t, vfs.Config{}, s)
				o := testOptions(s)
				o.GroupCommit = group
				armed := false
				o.Failpoint = func(p string) error {
					if armed && p == point {
						return errors.New("injected")
					}
					return nil
				}
				w := mustWriter(t, b, s, o)
				requireEnd(t, w, b, s)
				armed = true
				var err error
				for range 20 { // enough for a rotation
					if _, err = w.Append(context.Background(), testRecord(s)); err == nil {
						err = w.Flush(context.Background())
					}
					if err != nil {
						break
					}
					requireEnd(t, w, b, s)
				}
				if err == nil {
					t.Fatal("fixture: the failpoint was never reached")
				}
				armed = false
				if end, ok := w.End(); ok {
					t.Fatalf("End vouches for frame %d after %v", end, err)
				}
			})
		}
	}
}

// TestWriterEndPendingAndClosed: End does not vouch for a frame no sync
// covers yet, nor for anything once the writer is closed.
func TestWriterEndPendingAndClosed(t *testing.T) {
	s := testStream(1)
	b := simulator(t, vfs.Config{}, s)
	o := testOptions(s)
	o.GroupCommit = true
	w := mustWriter(t, b, s, o)
	requireEnd(t, w, b, s)
	mustAppend(t, w, s)
	if end, ok := w.End(); ok {
		t.Fatalf("End vouches for the unsynced frame %d", end)
	}
	if err := w.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	requireEnd(t, w, b, s)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if end, ok := w.End(); ok {
		t.Fatalf("End vouches for frame %d after Close", end)
	}
}
