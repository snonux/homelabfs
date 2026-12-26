package fsservice

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Range and pin edits can keep the manifest well-formed and leave every
// selection, receipt, visible byte and mixed fact unchanged.
func TestMixedCheckpointRetainedSources(t *testing.T) {
	_, in, _ := look5cRecovered(t)
	cp := *in.Evidence.Checkpoint
	in.Evidence.Checkpoint = &cp
	grant := cp.Manifest.Slots[0].Grant
	s := grant.Stream
	a := record.ArchiveRef{Stream: s, First: 1, Last: grant.Sequence, Artifact: record.ArtifactRef{
		Name: "retained", Length: 17, ChunkSize: record.ClosureChunkSize, SHA256: record.Hash{1}, ChunkRoot: record.Hash{2}}}
	p := record.RetentionPin{Category: 1, Stream: s, From: 1, Reference: record.Hash{3}}
	cp.Manifest.Archive = []record.ArchiveRef{a}
	cp.Manifest.Pins = []record.RetentionPin{p}
	if _, err := RecoverTransactions(t.Context(), in); err != nil {
		t.Fatalf("covered: %v", err)
	}
	for _, what := range []string{"past end", "other journal", "unlisted pin"} {
		t.Run(what, func(t *testing.T) {
			cp.Manifest.Archive[0], cp.Manifest.Pins[0] = a, p
			switch what {
			case "past end":
				cp.Manifest.Archive[0].Last = ^uint64(0)
			case "other journal":
				cp.Manifest.Archive[0].Stream.Journal[0] ^= 1
			case "unlisted pin":
				cp.Manifest.Pins[0].Stream.Journal[0] ^= 1
			}
			if _, err := record.EncodeMixedClosureCheckpoint(cp); err != nil {
				t.Fatalf("need valid wire bytes: %v", err)
			}
			if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
				t.Errorf("retained evidence outside sealed sources: %v", err)
			}
		})
	}
}
