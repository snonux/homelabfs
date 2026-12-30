package apply

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// TestReviewDuplicateBetweenSealAndMark: after a restart the SEAL before the kept record's mark is
// noted with the mark's slots, so as the floor it drops the receipt and the operation ID of an
// operation that lies after it. The operation's frames, journaled again, still must not be applied
// twice: the operation is in the journal's window, whose identities the replica keeps, also after a
// trim to that SEAL.
func TestReviewDuplicateBetweenSealAndMark(t *testing.T) {
	f := newFixture(t, "os")
	c := &f.config.Storage
	c.Reuse, c.Trim, c.IntervalBytes = true, true, 64
	a, fill := oid(20), oid(25)
	f.create("a", a)
	f.create("fill", fill)
	f.write(a, 0, []byte("retained"))
	if err := f.writer.Seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	last := f.selection.Through.Position.Sequence // below the SEAL
	start := len(f.journaled)
	f.write(a, 0, []byte("again"))
	dup := f.journaled[start:]
	mark := f.selection.Through.Position.Sequence
	data, journal, progress := fresh(t, "os", vfs.Config{}), fresh(t, "os", vfs.Config{}), fresh(t, "os", vfs.Config{})
	// Only CloseClean commits here. A commit on the way that had noted the SEAL would keep its own slots, one less.
	first := f.config
	first.Storage.IntervalBytes = 1 << 30
	r, err := f.replay(data, journal, progress, first)
	if err != nil {
		t.Fatal(err)
	}
	kept := r.Slots
	if err := r.Store.CloseClean(mark); err != nil {
		t.Fatal(err)
	}
	r, err = Recover(t.Context(), data, journal, progress, f.reader(), f.selection, f.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Store.Close() })
	var floor storage.Committed
	for i := 0; ; i++ {
		if c, ok := r.Store.Committed(); ok && storage.MarkSequence(c.Floor) > last {
			if floor.Epoch == 0 {
				floor = c
			} else if c.Epoch > floor.Epoch {
				break
			}
		}
		if i == 200 {
			t.Fatal("the SEAL never became the floor")
		}
		f.write(fill, 0, []byte{byte(i)})
		advance(t, f, &r)
		time.Sleep(2 * time.Millisecond)
	}
	at := storage.MarkSequence(floor.Floor)
	t.Logf("floor: SEAL %d with %d slots; the operation is slot %d, frames up to %d", at, floor.Floor.Slots, kept, mark)
	if at >= mark || floor.Floor.Slots != kept {
		t.Fatal("fixture: the floor is not the SEAL before the mark with the mark's slots")
	}
	if _, err := r.DropTo(floor.Floor); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.seen[dup[0].id]; !ok {
		t.Fatal("the trim forgot an operation that the journal still has")
	}
	slots := r.Slots
	var mutation record.FrameRef
	for _, j := range dup {
		p := j.payload
		if c, ok := p.(record.Commit); ok {
			c.Mutation = mutation
			p = c
		}
		mutation = f.append(j.id, p, j.selected)
	}
	err = advanceErr(t, f, &r)
	t.Logf("journaled again: %v; slots %d -> %d", err, slots, r.Slots)
	if r.Slots != slots {
		t.Fatal("applied twice")
	}
	f.oracle(r.Store)
}
