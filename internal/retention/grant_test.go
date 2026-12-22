package retention

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func grantReport(reasons ...Reason) Report {
	return Report{Streams: []StreamReport{{Stream: trimStream, ReclaimThrough: 6}}, Reasons: reasons}
}

func floorOf(g StreamGrant, tag uint16) record.CategoryFloor { return g.Floors[tag-1] }

func unknownFloors(g StreamGrant) int {
	n := 0
	for _, f := range g.Floors {
		if f.State == record.FloorUnknown {
			n++
		}
	}
	return n
}

// Each reason lands on its own wire tag, the lowest Keep wins, one-way folds
// apply, and the window only caps.
func TestGrantForFloors(t *testing.T) {
	g, through := GrantFor(grantReport(
		Reason{Category: CategoryReplica, Stream: trimStream, Keep: 9},
		Reason{Category: CategoryReplica, Stream: trimStream, Keep: 7},
		Reason{Category: CategoryPITR, Stream: trimStream, Keep: 8},
		Reason{Category: CategoryWindow, Stream: trimStream, Keep: 1},
		Reason{Category: CategoryHome, Stream: record.OriginStream{Journal: uid(99)}, Keep: 1, Unknown: true},
	), grantSurveys, trimStream, 8)
	if through != 6 || len(g.Floors) != record.RetentionCategories || g.Checkpoint != 8 || g.Stream != trimStream {
		t.Fatalf("grant %+v through %d", g, through)
	}
	want := map[uint16]uint64{record.CategoryReplica: 7, record.CategoryBackup: 8}
	for _, f := range g.Floors {
		if at := want[f.Category]; f.Floor != at || (at == 0) != (f.State == record.FloorNone) {
			t.Fatalf("floor %+v, want %d", f, at)
		}
	}
	if _, through := GrantFor(grantReport(), grantSurveys, trimStream, 5); through != 5 {
		t.Fatalf("cap above the checkpoint: %d", through)
	}
}

func TestGrantForUnknown(t *testing.T) {
	hold := Reason{Category: CategoryHome, Stream: trimStream, Keep: 3}
	unknown := Reason{Category: CategoryHome, Stream: trimStream, Unknown: true}
	global := Reason{Category: CategoryRecovery, Unknown: true}
	for name, tc := range map[string]struct {
		rep      Report
		surveyed []Category
		tag      uint16
		count    int
	}{
		"unknown after a hold":  {grantReport(hold, unknown), grantSurveys, record.CategoryHome, 1},
		"unknown before a hold": {grantReport(unknown, hold), grantSurveys, record.CategoryHome, 1},
		"volume-wide":           {grantReport(global), grantSurveys, record.CategoryRecovery, 1},
		"hold without position": {grantReport(Reason{Category: CategoryHome, Stream: trimStream}), grantSurveys, record.CategoryHome, 1},
		"removed replicas":      {grantReport(), []Category{CategoryCheckpoint, CategoryMembership}, record.CategoryReplica, 1},
		"checkpoint work":       {grantReport(), []Category{CategoryReplica, CategoryMembership}, record.CategoryCheckpoint, 1},
		"membership work":       {grantReport(), []Category{CategoryReplica, CategoryCheckpoint}, record.CategoryMembership, 1},
		"bad inventory":         {grantReport(Reason{Category: CategoryInventory, Stream: trimStream, Unknown: true}), grantSurveys, record.CategoryOrigin, 11},
		"unreported stream":     {Report{}, grantSurveys, record.CategoryOrigin, 11},
	} {
		g, through := GrantFor(tc.rep, tc.surveyed, trimStream, 8)
		if through != 0 || floorOf(g, tc.tag).State != record.FloorUnknown || unknownFloors(g) != tc.count {
			t.Errorf("%s: through %d, floors %+v", name, through, g.Floors)
		}
	}
}
