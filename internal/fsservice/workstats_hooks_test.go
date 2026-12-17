package fsservice

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/workstats"
)

// TestPlanPassesCountVisited pins the Visited hooks of newPlan and admitPlan
// (task i55): each counts every catalog item it passes over.
func TestPlanPassesCountVisited(t *testing.T) {
	var image storage.Image
	for i := range 7 {
		id := fsapi.ObjectID{Home: uid(1), Allocation: uid(uint64(100 + i))}
		image.Objects = append(image.Objects, storage.Object{Attr: fsapi.Attr{Object: id, Kind: fsapi.Regular}})
		image.Entries = append(image.Entries, storage.Entry{Parent: id, Name: "e"})
	}
	image.Entries = image.Entries[:5]
	before := workstats.Read()
	p := newPlan(image, fixedClock{}.Now())
	if got := workstats.Read().Sub(before).Visited; got != 12 {
		t.Fatalf("newPlan visited %d, want 12", got)
	}
	before = workstats.Read()
	if err := admitPlan(p, storage.Limits{}, 1<<20); err != nil {
		t.Fatal(err)
	}
	if got := workstats.Read().Sub(before).Visited; got != 7 {
		t.Fatalf("admitPlan visited %d, want 7", got)
	}
}
