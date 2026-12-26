package receiver

import "testing"

func TestStageHolderDoesNotWrapAnIndexToTheFirstPiece(t *testing.T) {
	h := &StageHolder{manifest: []byte("first")}
	for _, i := range []uint64{1 << 42, ^uint64(0)} {
		req := StageRequest{Part: PartManifest, Index: i, Count: 1}
		got, err := h.Fetch(t.Context(), req)
		if err != nil || len(got) != 1 || got[0].Code != StageNotHeld || len(got[0].Data) != 0 {
			t.Fatal(got, err)
		}
	}
	if _, err := h.Fetch(t.Context(), StageRequest{Part: PartManifest, Index: ^uint64(0), Count: 2}); err == nil {
		t.Fatal("wrapped batch")
	}
}
