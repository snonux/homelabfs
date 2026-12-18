package fsservice

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/workstats"
)

// TestPlanPassesCountVisited pins the Visited hooks of the planning paths
// (task i55; rewritten by task 7z4, whose plan reads lazily): every catalog
// item a plan, its budget check, STATFS's count or the store's index passes
// over is counted.
func TestPlanPassesCountVisited(t *testing.T) {
	visited := func(run func()) int64 {
		t.Helper()
		before := workstats.Read()
		run()
		return workstats.Read().Sub(before).Visited
	}
	// The image plan (frozen controlled and logical paths) indexes every
	// object and name once; countImage passes over every object.
	var image storage.Image
	for i := range 7 {
		id := fsapi.ObjectID{Home: uid(1), Allocation: uid(uint64(100 + i))}
		image.Objects = append(image.Objects, storage.Object{Attr: fsapi.Attr{Object: id, Kind: fsapi.Regular}})
		image.Entries = append(image.Entries, storage.Entry{Parent: id, Name: "e"})
	}
	image.Entries = image.Entries[:5]
	var p *plan
	if got := visited(func() { p = newPlan(image, fixedClock{}.Now()) }); got != 12 {
		t.Fatalf("newPlan visited %d, want 12", got)
	}
	if got := visited(func() { countImage(image) }); got != 7 {
		t.Fatalf("countImage visited %d, want 7", got)
	}
	// admitPlan passes over the objects the plan holds: none on a fresh plan,
	// then the three it read.
	if got := visited(func() { _ = admitPlan(p, storage.Limits{}, 1<<20) }); got != 0 {
		t.Fatalf("admitPlan on a fresh plan visited %d, want 0", got)
	}
	for _, o := range image.Objects[:3] {
		if _, err := p.object(o.Attr.Object); err != nil {
			t.Fatal(err)
		}
	}
	if got := visited(func() { _ = admitPlan(p, storage.Limits{}, 1<<20) }); got != 3 {
		t.Fatalf("admitPlan after three reads visited %d, want 3", got)
	}

	// The store plan: 1 per object or name read, 1 + names for a name list.
	f := setup(t, "sim")
	f.start()
	root := f.c.Storage.Root
	for _, name := range []string{"a", "b", "c"} {
		f.create(root, name)
	}
	store := f.service.applied.Store
	lazy, err := storePlan(t.Context(), store, fixedClock{}.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := visited(func() { _, _ = lazy.object(root) }); got != 1 {
		t.Fatalf("object read visited %d, want 1", got)
	}
	if got := visited(func() { _, _ = lazy.object(root) }); got != 0 {
		t.Fatalf("cached object read visited %d, want 0", got)
	}
	if got := visited(func() { _, _ = lazy.entry(root, "a") }); got != 1 {
		t.Fatalf("name read visited %d, want 1", got)
	}
	if got := visited(func() { _, _ = lazy.source.names(root, 2) }); got != 3 {
		t.Fatalf("name list of 2 visited %d, want 3", got)
	}
	// The store's whole-catalog index passes (VerifyIndex at open, the
	// rebuild at load) visit every object and name: root, three files, three
	// names. ReadDir counts each name it returns: since S4b its seek in ent
	// starts after the cursor, so the cursor itself is not passed.
	if got := visited(func() { _, _ = store.VerifyIndex(t.Context()) }); got != 7 {
		t.Fatalf("VerifyIndex visited %d, want 7", got)
	}
	if got := visited(func() { _, _ = store.ReadDir(t.Context(), root, "a", 1) }); got != 1 {
		t.Fatalf("a READDIR page of 1 after a cursor visited %d, want 1", got)
	}
}
