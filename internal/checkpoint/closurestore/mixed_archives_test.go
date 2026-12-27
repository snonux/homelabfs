package closurestore

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func TestMixedArchiveBudget(t *testing.T) {
	a := record.ArchiveRef{Artifact: record.ArtifactRef{Length: 1, SHA256: record.Hash{1}}}
	b := record.ArchiveRef{Artifact: record.ArtifactRef{Length: (64 << 20) - 1, SHA256: record.Hash{2}}}
	if err := mixedArchiveBudget([]record.ArchiveRef{a, b}); err != nil {
		t.Fatal(err)
	}
	b.Artifact.Length++
	for _, list := range [][]record.ArchiveRef{nil, {a, a}, {a, b}, {b, a}, {{}}, make([]record.ArchiveRef, 4097)} {
		if err := mixedArchiveBudget(list); !errors.Is(err, ErrRefused) {
			t.Fatalf("invalid set of %d: %v", len(list), err)
		}
	}
	b.Artifact.Length = ^uint64(0)
	if err := mixedArchiveBudget([]record.ArchiveRef{a, b}); !errors.Is(err, ErrRefused) {
		t.Fatal("length overflow", err)
	}
}
