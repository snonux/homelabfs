package apply

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// TestDuplicateAfterTheWindowIsRefused (storage step S6, plan 4 item 5;
// design Storage-core.md 6.1 "D3: why a trimmed receipt is not needed";
// review k55s6 round 1 point 5): per kind, an operation's frames are
// journaled again with the same operation ID after its first apply left
// the window. That is, a commit with Trim on deleted its receipt and
// operation ID (the store's receipt floor), and DropTo removed it from the
// applied history's seen identities. No receipt then catches the repeat,
// so the store must refuse it by the kind's precondition in 6.1's table
// (expected revisions and name states, an existing object, a retired
// allocation, a reclaimed object) and change nothing.
func TestDuplicateAfterTheWindowIsRefused(t *testing.T) {
	a, fill := oid(20), oid(25)
	kinds := map[string]struct {
		setup func(f *fixture)
		op    func(f *fixture)
	}{
		"create":   {nil, func(f *fixture) { f.create("b", oid(21)) }},
		"unlink":   {nil, func(f *fixture) { f.unlink("a") }},
		"rename":   {nil, func(f *fixture) { f.rename("a", "c") }},
		"write":    {nil, func(f *fixture) { f.write(a, 0, []byte("again")) }},
		"truncate": {nil, func(f *fixture) { f.truncate(a, 3) }},
		"setattr": {nil, func(f *fixture) {
			mode := uint16(0600)
			o := f.objects[a]
			o.meta.Mode = mode
			f.objects[a] = o
			f.commit(record.Setattr{Object: a, Mask: 1, Mode: &mode}, 10, record.Redo{Objects: []record.ObjectEdit{f.change(a)}})
		}},
		"link": {nil, func(f *fixture) {
			entry := f.entry("alias", &a)
			ledger := f.ledger(a, nil, []record.Reference{{Parent: oid(4), Name: "alias", EntryRevision: entry.After.Revision}})
			f.commit(record.Link{Source: a, TargetParent: oid(4), TargetName: "alias"}, 4, record.Redo{Objects: []record.ObjectEdit{f.change(oid(4)), f.change(a)}, Entries: []record.EntryEdit{entry}, Ledgers: []record.LedgerEdit{ledger}})
		}},
		"reclaim": {func(f *fixture) {
			f.create("r", oid(22))
			f.unlink("r")
		}, func(f *fixture) {
			o := f.objects[oid(22)]
			f.next++
			f.append(uid(f.next), record.Reclaim{Object: oid(22), ExpectedObjectRevision: o.meta.Revision, ExpectedLedgerRevision: o.ledger, Retention: f.selection.Effects[0]}, true)
			delete(f.objects, oid(22))
		}},
	}
	for name, k := range kinds {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, "sim")
			f.config.Storage.Reuse, f.config.Storage.Trim = true, true
			f.config.Storage.IntervalBytes = 64 // a cut after (almost) every apply
			f.create("a", a)
			f.write(a, 0, []byte("retained"))
			f.create("fill", fill)
			if k.setup != nil {
				k.setup(f)
			}
			start := len(f.journaled)
			k.op(f)
			dup := f.journaled[start:]
			opSeq := f.selection.Through.Position.Sequence
			step := 0
			filler := func() {
				if err := f.writer.Seal(t.Context()); err != nil {
					t.Fatal(err)
				}
				step++
				f.write(fill, 0, []byte{byte(step)})
			}
			for range 3 {
				filler()
			}
			r, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), f.config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = r.Store.Close() })
			// Advance until a committed floor is past the operation and a
			// later commit has started, so its receipt and operation ID are
			// gone from the store (trimReceipts runs at the next cut).
			var floor storage.Committed
			for i := 0; ; i++ {
				c, ok := r.Store.Committed()
				if ok && storage.MarkSequence(c.Floor) > opSeq {
					if floor.Epoch == 0 {
						floor = c
					} else if c.Epoch > floor.Epoch {
						break
					}
				}
				if i == 200 {
					t.Fatalf("no committed floor past the operation at %d: %+v", opSeq, c)
				}
				filler()
				advance(t, f, &r)
				time.Sleep(2 * time.Millisecond)
			}
			id := dup[0].id
			if _, err := r.DropTo(floor.Floor); err != nil {
				t.Fatalf("DropTo: %v", err)
			}
			if _, kept := r.seen[id]; kept {
				t.Fatal("DropTo kept the operation in seen")
			}
			// The client's retry, journaled again as new frames with the
			// same operation ID.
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
			if err == nil {
				t.Fatal("duplicate applied")
			}
			if strings.Contains(err.Error(), "operation identity reused") {
				t.Fatalf("refused by a receipt the window should have trimmed: %v", err)
			}
			t.Logf("refused: %v", err)
			f.oracle(r.Store)
		})
	}
}

// advance applies the frames journaled after the applied history.
func advance(t *testing.T, f *fixture, r *Result) {
	t.Helper()
	if err := advanceErr(t, f, r); err != nil {
		t.Fatalf("advance: %v", err)
	}
}

func advanceErr(t *testing.T, f *fixture, r *Result) error {
	t.Helper()
	end := r.history.base + uint64(len(r.history.entries))
	reader, err := segment.OpenReader(t.Context(), f.source, f.stream, segment.RecoveryOptions{}, f.position(1))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	var entries []segment.Entry
	for {
		e, err := reader.Next(context.Background())
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if e.Reference.Position.Sequence > end {
			entries = append(entries, e)
		}
	}
	sel := r.Selection()
	for _, e := range entries {
		for _, ref := range f.selection.Effects {
			if ref == e.Reference {
				sel.Effects = append(sel.Effects, ref)
			}
		}
	}
	sel.Through = f.selection.Through
	return r.AdvanceAppended(t.Context(), entries, sel)
}
