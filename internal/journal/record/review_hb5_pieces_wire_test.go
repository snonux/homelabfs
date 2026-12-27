package record

import (
	"slices"
	"testing"
)

// A StageChunk of a build before Offset is refused and never read as something
// else: the kinds carry no version, so the size of the body has to tell.
func TestReviewHB5PiecesOldStageChunkIsRefused(t *testing.T) {
	for name, c := range map[string]StageChunk{
		"not held": {Checkpoint: Hash{1}, Part: 1, Index: 2, Code: 1},
		"empty":    {Checkpoint: Hash{1}, Part: 1},
		"text":     {Checkpoint: Hash{1}, Part: 3, Artifact: "base", Index: 1, Length: 9 << 20, Data: slices.Repeat([]byte("abcd"), 1<<20)},
		"zeros":    {Checkpoint: Hash{1}, Part: 3, Artifact: "base", Length: 4 << 20, Data: make([]byte, 4<<20)},
		"short":    {Checkpoint: Hash{1}, Part: 3, Artifact: "base", Length: 3, Data: make([]byte, 3)},
	} {
		b, err := marshal(c)
		if err != nil {
			t.Fatal(name, err)
		}
		at := len(b) - len(c.Data) - 4 - 2 - 8 - 4 // before the data, its size, Code and Length
		if old := slices.Delete(slices.Clone(b), at, at+4); unmarshal(old, new(StageChunk), true) == nil {
			t.Fatalf("%s: the old body was read", name)
		}
	}
}
