package book

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/vfs"
)

func abortOf(first record.NormalRef) record.SnapshotBarrier {
	end := requested()
	end.Phase, end.Previous, end.Reason = record.SnapshotAborted, &first, 4
	return end
}

// harmBook does to a's book file what a disk or an operator may: before is its
// content at an earlier time.
func harmBook(t *testing.T, a *node, harm string, before []byte) {
	t.Helper()
	ctx, name := t.Context(), "records.log"
	data := readFile(t, a.sim, name)
	f, err := a.sim.Open(ctx, name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	switch harm {
	case "gone":
		err = a.sim.Unlink(ctx, name)
	case "last entry":
		_, err = f.WriteAt(ctx, []byte{data[len(data)-1] ^ 1}, int64(len(data)-1))
	case "older":
		err = f.Truncate(ctx, int64(len(before)))
	}
	if err := errors.Join(err, f.Sync(ctx), f.Close(), a.sim.SyncDir(ctx, ".")); err != nil {
		t.Fatal(err)
	}
}

// unlinkStream removes the files of a's stream, as trims do in the end.
func unlinkStream(t *testing.T, a *node, stream record.OriginStream) {
	t.Helper()
	dir := segment.OriginDirectory(stream)
	if err := errors.Join(a.sim.Rename(t.Context(), dir, "trimmed"), a.sim.SyncDir(t.Context(), parent(dir)), a.sim.SyncDir(t.Context(), ".")); err != nil {
		t.Fatal(err)
	}
}

// Q1 of the qb5 review. After a trim the book file is A's only copy of a record.
// Without it no service opens that does not know the record: B gives it back, or
// it is said to be missing, by A and also when A is asked as B.
func TestLostBookIsNoticedAfterATrim(t *testing.T) {
	for _, harm := range []string{"none", "gone", "last entry", "older"} {
		for _, trimmed := range []bool{false, true} {
			for _, settled := range []bool{false, true} {
				for _, partner := range []string{"old", "new", "new, asks A"} {
					t.Run(fmt.Sprintf("%s, trimmed %v, B has it %v, partner %s", harm, trimmed, settled, partner), func(t *testing.T) {
						a, b, c := newNode(t, 1), newNode(t, 2), newNode(t, 3)
						r, _ := join(t, a, b)
						before := readFile(t, a.sim, "records.log")
						first := write(t, r, requested())
						if settled {
							settle(t, r)
						}
						if n := a.book.Durable(t.Context(), []record.NormalRef{first}); n != 1 {
							t.Fatal("not durable")
						}
						old := a.stream
						harmBook(t, a, harm, before)
						if trimmed {
							unlinkStream(t, a, old)
						}
						a.crash()
						l := &link{a: a, b: b}
						switch partner {
						case "new":
							l.b = c
						case "new, asks A":
							l.a, l.b = c, a
						}
						records, err := l.join(t.Context())
						lost := trimmed && harm != "none" && (partner != "old" || !settled)
						if lost {
							if _, own := a.book.Entries(t.Context()); err == nil || !errors.Is(own, ErrMissing) {
								t.Fatalf("a service without the record: %v, %v", err, own)
							}
							return
						}
						if err != nil || len(records.Entries()) != 1 || records.Entries()[0].Ref != first {
							t.Fatalf("%v, %v", err, records)
						}
					})
				}
			}
		}
	}
}

// An older book gets back from the stream what is still there. That must not make
// up for the record that is gone.
func TestRetainedRecordsDoNotHideALostOne(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	before := readFile(t, a.sim, "records.log")
	first := write(t, r, requested())
	if n := a.book.Durable(t.Context(), []record.NormalRef{first}); n != 1 {
		t.Fatal("not durable")
	}
	unlinkStream(t, a, a.stream)
	// The next lifetime writes the end into its own stream, which stays.
	a.crash()
	r, _ = join(t, a, b)
	write(t, r, abortOf(first))
	harmBook(t, a, "older", before)
	a.crash()
	if len(a.book.items) != 1 {
		t.Fatalf("%d items: not the case this test is about", len(a.book.items))
	}
	if _, err := a.book.Entries(t.Context()); !errors.Is(err, ErrMissing) || !strings.Contains(err.Error(), "1 of node") {
		t.Fatalf("the lost record is not noticed: %v", err)
	}
}

// failingNotes fails every write of the let-go file while bad.
type failingNotes struct {
	*vfs.Simulator
	bad bool
}

type failingNote struct {
	vfs.File
	f *failingNotes
}

func (f *failingNotes) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	file, err := f.Simulator.Open(ctx, name, flag, mode)
	if err != nil || !strings.HasPrefix(name, "snapshot-let-go-") {
		return file, err
	}
	return failingNote{file, f}, nil
}

func (f failingNote) Sync(ctx context.Context) error {
	if f.f.bad {
		return errors.New("injected")
	}
	return f.File.Sync(ctx)
}

// A record may leave the stream only once the note about it is durable. Nothing is
// written for one that the book lacks, and a second question writes nothing.
func TestLetGoOnlyWithTheNote(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	first := write(t, r, requested())
	name := a.book.letGoName()
	disk := &failingNotes{Simulator: a.sim}
	a.book.streams = disk
	want := func(why string, n int, refs ...record.NormalRef) {
		t.Helper()
		if got := a.book.Durable(t.Context(), refs); got != n {
			t.Fatalf("%s: %d, want %d", why, got, n)
		}
	}
	other := first
	other.Sequence++
	want("an unknown record", 0, other)
	if _, err := a.sim.Stat(t.Context(), name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a file without a record that was let go: %v", err)
	}
	want("one of two", 1, first, other)
	disk.bad = true
	want("known to be let go", 1, first)
	second := write(t, r, abortOf(first))
	want("the note fails", 1, first, second)
	disk.bad = false
	want("the note works again", 2, first, second)
	size := len(readFile(t, a.sim, name))
	want("asked again", 2, first, second)
	if got := len(readFile(t, a.sim, name)); got != size {
		t.Fatalf("the file grew from %d to %d", size, got)
	}
	a.crash()
	if len(a.book.letGo) != 2 || a.book.missingLocked() != 0 {
		t.Fatalf("after a crash: %d let go, %d missing", len(a.book.letGo), a.book.missingLocked())
	}
}

// A note file that cannot be read refuses the start: nobody knows then what the
// book must hold.
func TestUnreadableNotesRefuseTheStart(t *testing.T) {
	a := newNode(t, 1)
	log, err := barrier.OpenLog(t.Context(), a.sim, a.book.letGoName(), a.book.log.Stream())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(t.Context(), a.launch(), letGoKind, []byte("short")); err != nil {
		t.Fatal(err)
	}
	if err := a.start(); err == nil || !strings.Contains(err.Error(), "unknown entry 1") {
		t.Fatalf("%v", err)
	}
}
