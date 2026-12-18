package storage

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/vfs"
)

// reuseOSFixture is fixtureFor("os") formatted with Reuse on: a store that
// Reopen can reuse (S5 tests).
func reuseOSFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, next: 10, dataDir: t.TempDir(), journalDir: t.TempDir()}
	for _, p := range []string{f.dataDir, f.journalDir} {
		if err := os.Chmod(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	d, err := vfs.NewOS(t.Context(), f.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	j, err := vfs.NewOS(t.Context(), f.journalDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(); _ = j.Close() })
	f.data, f.journal = d, j
	f.config = Config{Volume: uuid(1), Root: objectID(1), OwnerUID: uint32(os.Getuid()), Reuse: true}
	root := Object{Descriptor: Descriptor{objectID(1), fsapi.Directory, uuid(4)}, Attr: attrs(objectID(1), fsapi.Directory, 2), LedgerRevision: 1, Parent: &Parent{Revision: 1, Object: objectID(1)}}
	f.store, err = Format(t.Context(), f.data, f.journal, f.config, root, f.position())
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) position() fsapi.Position {
	return fsapi.Position{Volume: uuid(1), Generation: uuid(2), Configuration: uuid(3), Epoch: 1}
}

// journalMark is a journal mark at frame seq with slots applied slots (a
// test value: the store does not read the journal).
func journalMark(f *fixture, seq, slots uint64) index.Mark {
	p := f.position()
	p.Sequence = seq
	h := [32]byte{byte(seq)}
	return index.Mark{Frame: index.FrameRef{StreamKind: 1, Position: p}, History: h, Prefix: h, Slots: slots}
}

// TestReuseCommitRefusesMarkGoingBack (S5, C2): with Reuse on, a commit
// whose journal mark has fewer slots than the previous record's is
// refused: no record is written and the store stops serving. The previous
// record is forged ahead of the store's mark.
func TestReuseCommitRefusesMarkGoingBack(t *testing.T) {
	f, _ := reuseFixture(t, true)
	f.apply(f.create("a", fsapi.Regular, objectID(20)))
	f.store.Note(journalMark(f, 3, 1))
	if err := f.store.flushLayer(t.Context(), false); err != nil {
		t.Fatalf("a mark that moves forward: %v", err)
	}
	before, _ := readRecord(t, f.store.idx)
	if before.Through.Slots != 1 {
		t.Fatalf("record mark slots %d, want 1", before.Through.Slots)
	}
	// The forged record: the previous commit claims more slots than the
	// mark the next commit names.
	forged := before
	forged.Through.Slots = 9
	f.store.committed.Store(&forged)
	f.apply(f.write(objectID(20), 0, []byte("x")))
	f.store.Note(journalMark(f, 4, 2))
	if err := f.store.flushLayer(t.Context(), false); !errors.Is(err, fsapi.IO) {
		t.Fatalf("commit with a mark going back from 9 to 2 slots: %v, want C2's refusal", err)
	}
	if after, _ := readRecord(t, f.store.idx); after.Epoch != before.Epoch {
		t.Fatalf("record %d written after a refused C2 (was %d)", after.Epoch, before.Epoch)
	}
	if _, err := f.store.Totals(t.Context()); err == nil {
		t.Fatal("store serves after a refused C2")
	}
}

// TestRedoCreationDropsLostSums (S5, R7): an interval lost in a crash
// created an object and wrote its payload and sum records (sums go to the
// index directly, outside the layer). The reused store's redo creates the
// object again and writes a different block; a read of the whole file
// must see the redo's bytes and a hole, not fail on the lost interval's
// sum for the hole.
func TestRedoCreationDropsLostSums(t *testing.T) {
	f := reuseOSFixture(t)
	f.store.Note(journalMark(f, 1, 0))
	if err := f.store.flushLayer(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	// The lost interval: applied, payload and sums written, never committed.
	x := objectID(30)
	create := f.create("x", fsapi.Regular, x)
	f.apply(create)
	f.apply(f.write(x, 0, bytes.Repeat([]byte("A"), 2*BlockSize)))
	if err := f.store.Abandon(); err != nil {
		t.Fatal(err)
	}
	s, rec, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if rec.Through.Frame.Position.Sequence != 1 {
		t.Fatalf("reopened at frame %d, want 1", rec.Through.Frame.Position.Sequence)
	}
	f.store = s
	if _, err = s.Stat(t.Context(), x); !errors.Is(err, fsapi.NotFound) {
		t.Fatalf("the lost creation is in the reused catalog: %v", err)
	}
	// The redo: the same creation again (same operation, same slot); its
	// first block stays a hole.
	if err = s.ApplyAt(t.Context(), create, journalMark(f, 2, 1)); err != nil {
		t.Fatal(err)
	}
	write := f.write(x, BlockSize, []byte("B"))
	if err = s.ApplyAt(t.Context(), write, journalMark(f, 3, 2)); err != nil {
		t.Fatal(err)
	}
	if err = s.RecoverDone(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, BlockSize+1)
	n, err := s.Read(t.Context(), x, got, 0)
	if err != nil {
		t.Fatalf("read after the redo: %v (a sum of the lost interval survived)", err)
	}
	want := append(make([]byte, BlockSize), 'B')
	if !bytes.Equal(got[:n], want) {
		t.Fatalf("read %d bytes, want a hole and B", n)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
}
