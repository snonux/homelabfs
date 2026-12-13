package retention

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// TestWireTagRoundTrip pins the E4 table: every wire tag maps to exactly one
// category, and that category maps back to the same tag.
func TestWireTagRoundTrip(t *testing.T) {
	want := []struct {
		tag uint16
		cat Category
	}{
		{record.CategoryOrigin, CategoryOrigin},
		{record.CategoryReplica, CategoryReplica},
		{record.CategoryCatchup, CategoryCatchUp},
		{record.CategoryHome, CategoryHome},
		{record.CategoryTransaction, CategoryTransaction},
		{record.CategoryResult, CategoryResult},
		{record.CategorySnapshot, CategorySnapshot},
		{record.CategoryBackup, CategoryBackup},
		{record.CategoryRecovery, CategoryRecovery},
		{record.CategoryCheckpoint, CategoryCheckpoint},
		{record.CategoryMembership, CategoryMembership},
	}
	if len(want) != record.RetentionCategories {
		t.Fatalf("table has %d rows, E4 has %d tags", len(want), record.RetentionCategories)
	}
	seen := map[Category]uint16{}
	for _, w := range want {
		got, err := CategoryFromWire(w.tag)
		if err != nil || got != w.cat {
			t.Fatalf("CategoryFromWire(%d) = %v, %v; want %v", w.tag, got, err, w.cat)
		}
		if prev, dup := seen[got]; dup {
			t.Fatalf("tags %d and %d both map to %v", prev, w.tag, got)
		}
		seen[got] = w.tag
		back, err := got.WireTag()
		if err != nil || back != w.tag {
			t.Fatalf("%v.WireTag() = %d, %v; want %d", got, back, err, w.tag)
		}
		if got.String() == "unknown-category" {
			t.Fatalf("category for tag %d has no name", w.tag)
		}
	}
}

// TestWireTagFolds pins the one-way folds: Transfer and PITR have no tag of
// their own and are carried by the E4 category whose floor source names them.
func TestWireTagFolds(t *testing.T) {
	for cat, tag := range map[Category]uint16{
		CategoryTransfer: record.CategoryCatchup,
		CategoryPITR:     record.CategoryBackup,
	} {
		got, err := cat.WireTag()
		if err != nil || got != tag {
			t.Fatalf("%v.WireTag() = %d, %v; want %d", cat, got, err, tag)
		}
		if back, _ := CategoryFromWire(tag); back == cat {
			t.Fatalf("tag %d decodes to the folded category %v", tag, cat)
		}
	}
}

func TestWireTagRefusesUnknown(t *testing.T) {
	for _, tag := range []uint16{0, record.RetentionCategories + 1, 255, 65535} {
		if c, err := CategoryFromWire(tag); err == nil {
			t.Fatalf("CategoryFromWire(%d) = %v, want refusal", tag, c)
		}
	}
	// Inventory and Window qualify the stream itself; no wire floor exists.
	for _, c := range []Category{0, CategoryInventory, CategoryWindow, 200} {
		if tag, err := c.WireTag(); err == nil {
			t.Fatalf("%v.WireTag() = %d, want refusal", c, tag)
		}
	}
}
