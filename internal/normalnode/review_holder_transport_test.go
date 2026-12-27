package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Ask explicitly for the replacement's digest. Merely requesting the original
// digest would get NOT_HELD even from a holder built over the wrong manifest.
func TestReviewHolderDoesNotOfferReplacement(t *testing.T) {
	w := newCoveredWorld(t, 5754)
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatalf("published holder: %v", err)
	}
	cfg := &runsConfig{capacity: replicaCapacity{authority: m.Authority, digest: record.Hash{1}}}
	c := &CatchUp{repl: w.c.repl, roles: RoleConfig{runs: cfg}, journals: w.c.journals}
	peer := catchUpTransport{ctx: t.Context(), catchUp: c}
	req := record.StageRequest{Checkpoint: h.Checkpoint(), Part: uint8(receiver.PartChunk), Artifact: m.Baseline.Name, Count: 1}
	if got := peer.holdStage(t.Context(), req); len(got) != 1 || got[0].Code != receiver.StageOK || len(got[0].Data) == 0 {
		t.Fatal("the selected checkpoint must serve its first baseline chunk")
	}
	m.Checkpoint[1] ^= 1
	other, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	req.Checkpoint, err = record.ClosureCheckpointDigest(m)
	if err != nil || req.Checkpoint == h.Checkpoint() {
		t.Fatalf("replacement checkpoint: %v", err)
	}
	req.Count = 2
	for _, part := range []receiver.StagePart{receiver.PartChunk, receiver.PartTable, receiver.PartManifest} {
		d := &changedManifest{Backend: w.disk, replacement: other}
		c.journals = NewSharedJournals(d, trimLimits)
		req.Part = uint8(part)
		if part == receiver.PartManifest {
			req.Artifact = ""
		}
		checkReplacementRefusal(t, peer.holdStage(t.Context(), req), req)
	}
}

func checkReplacementRefusal(t *testing.T, got []receiver.StageChunk, req record.StageRequest) {
	t.Helper()
	if len(got) != int(req.Count) {
		t.Fatalf("got %d replies for %d requested pieces", len(got), req.Count)
	}
	for i, chunk := range got {
		if chunk.Code != receiver.StageNotHeld || chunk.Length != 0 || len(chunk.Data) != 0 ||
			chunk.Checkpoint != req.Checkpoint || chunk.Index != uint64(i) ||
			uint8(chunk.Part) != req.Part || chunk.Artifact != req.Artifact {
			t.Fatalf("part %d piece %d: code %v, length %d, bytes %d", req.Part, i, chunk.Code, chunk.Length, len(chunk.Data))
		}
	}
}
