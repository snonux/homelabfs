package apply

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// TestDropToKeepsSplitOperation (task q65): a rotation can put a SEAL
// between a MUTATION and its COMMIT, which carry one operation ID, and that
// SEAL can become the floor. The COMMIT is retained, so a restart still
// finds the ID; DropTo must not report it as dropped.
func TestDropToKeepsSplitOperation(t *testing.T) {
	f := newFixture(t, "sim")
	f.config.Storage.Reuse = true
	f.create("a", oid(30))
	f.next++
	split := uid(f.next)
	o := f.objects[oid(30)]
	o.meta.Size, o.data = 1, []byte("x")
	f.objects[oid(30)] = o
	redo := record.Redo{Objects: []record.ObjectEdit{f.change(oid(30))}}
	m := record.Mutation{Intent: record.Intent{Kind: 8, Arguments: record.Write{Object: oid(30), Data: []byte("x")}, SelectedMetadata: slices.Clone(redo.Objects)}, Redo: redo}
	ref := f.append(split, m, false)
	if err := f.writer.Seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.append(split, record.Commit{Mutation: ref, Authority: f.authority()}, true)
	r, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), f.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Store.Close() })
	create := r.history.entries[r.history.selected[1]].Record.Header.Operation
	dropped, err := r.DropTo(sealMark(r.history.seals[0], 1))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(dropped, create) {
		t.Fatalf("fixture: the create's ID %v was not dropped", create)
	}
	if slices.Contains(dropped, split) {
		t.Fatalf("ID %v dropped although its COMMIT is retained", split)
	}
}
