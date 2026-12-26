package receiver

import (
	"crypto/sha256"
	"math"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func TestStageBytesIncludesBothCopiesAndTables(t *testing.T) {
	const chunk = uint64(record.ClosureChunkSize)
	a := record.ArtifactRef{Name: "baseline", Length: chunk, ChunkSize: record.ClosureChunkSize}
	b := record.ArtifactRef{Name: "history", Length: chunk + 1, ChunkSize: record.ClosureChunkSize}
	refs, err := stageArtifacts(record.ClosureCheckpoint{Baseline: a, Archive: []record.ArchiveRef{{Artifact: b}, {Artifact: b}}})
	if err != nil {
		t.Fatal(err)
	}
	const metadata = 701
	want := metadata + 2*(a.Length+b.Length) + 3*sha256.Size
	if got, err := stageBytes(metadata, refs); err != nil || got != want {
		t.Fatalf("want %d got %d: %v", want, got, err)
	}
	if _, err := stageBytes(math.MaxUint64, refs); err == nil {
		t.Fatal("total wrapped")
	}
	for _, length := range []uint64{math.MaxUint64, chunk*(maxStagePart/sha256.Size) + 1} {
		a.Length = length
		if _, err := stageBytes(0, []record.ArtifactRef{a}); err == nil {
			t.Fatalf("accepted length %d", length)
		}
	}
}
