package origintxn

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Check the prefix arithmetic separately from seal verification. Skipping
// an instance can leave consecutive frame numbers and vice versa.
func TestMixedArchiveThroughBoundaries(t *testing.T) {
	a := record.OriginStream{Journal: id(1)}
	b := record.OriginStream{Journal: id(2)}
	ends := sealedEnds{a: {Stream: a, First: 1, Through: 4}, b: {Stream: b, First: 1, Through: 7}}
	request := map[record.OriginStream]uint64{a: 4, b: 5}
	list := []record.ArchiveRef{
		{Stream: a, First: 1, Last: 2},
		{Stream: a, FirstIndex: 1, LastIndex: 1, First: 3, Last: 4},
		{Stream: b, First: 1, Last: 5},
	}
	if err := ends.checkArchiveThrough(list, request); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func([]record.ArchiveRef){
		"index gap":  func(r []record.ArchiveRef) { r[1].FirstIndex, r[1].LastIndex = 2, 2 },
		"frame gap":  func(r []record.ArchiveRef) { r[1].First = 4 },
		"late index": func(r []record.ArchiveRef) { r[2].FirstIndex, r[2].LastIndex = 1, 1 },
		"late frame": func(r []record.ArchiveRef) { r[2].First = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			refs := slices.Clone(list)
			edit(refs)
			if err := ends.checkArchiveThrough(refs, request); !errors.Is(err, ErrContradiction) {
				t.Fatalf("noncontiguous prefix: %v", err)
			}
		})
	}
}
