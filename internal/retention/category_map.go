package retention

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The explicit mapping between Category and the E4 wire tags
// (docs/spec/Checkpoints.md E4, record.Category*; X01, decided 2026-12-13
// under the owner's delegation; the owner may override). The Category
// numbers are local and differ from the tags; never cast one to the other.
//
// Every E4 tag decodes to exactly one Category, which encodes back to it.
// Transfer and PITR have no tag of their own: they fold one way into CATCHUP
// ("cooperative transfer") and BACKUP ("point-in-time recovery"). Inventory
// and Window qualify the stream itself and have no wire floor.

var wireToCategory = map[uint16]Category{
	record.CategoryOrigin:      CategoryOrigin,
	record.CategoryReplica:     CategoryReplica,
	record.CategoryCatchup:     CategoryCatchUp,
	record.CategoryHome:        CategoryHome,
	record.CategoryTransaction: CategoryTransaction,
	record.CategoryResult:      CategoryResult,
	record.CategorySnapshot:    CategorySnapshot,
	record.CategoryBackup:      CategoryBackup,
	record.CategoryRecovery:    CategoryRecovery,
	record.CategoryCheckpoint:  CategoryCheckpoint,
	record.CategoryMembership:  CategoryMembership,
}

// categoryFolds are the one-way category-to-tag folds.
var categoryFolds = map[Category]uint16{
	CategoryTransfer: record.CategoryCatchup,
	CategoryPITR:     record.CategoryBackup,
}

var categoryToWire = func() map[Category]uint16 {
	out := make(map[Category]uint16, len(wireToCategory)+len(categoryFolds))
	for tag, c := range wireToCategory {
		out[c] = tag
	}
	for c, tag := range categoryFolds {
		out[c] = tag
	}
	return out
}()

// CategoryFromWire returns the Category of an E4 wire tag. An unknown tag is
// refused, never mapped to a default.
func CategoryFromWire(tag uint16) (Category, error) {
	if c, ok := wireToCategory[tag]; ok {
		return c, nil
	}
	return 0, fmt.Errorf("retention: unknown E4 category tag %d", tag)
}

// WireTag returns the E4 wire tag that carries c. Inventory, Window and
// unknown categories have no tag and are refused.
func (c Category) WireTag() (uint16, error) {
	if tag, ok := categoryToWire[c]; ok {
		return tag, nil
	}
	return 0, fmt.Errorf("retention: category %v has no E4 wire tag", c)
}
