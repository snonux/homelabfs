package normalnode

import (
	"context"
	"errors"
	"maps"
	"path"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Work from the holder's bytes, without asking the receiver for its list of files.
func reviewClaimInfo(t *testing.T, f roomCheckFixture) (string, record.ArtifactRef, record.ArtifactRef) {
	t.Helper()
	ctx := t.Context()
	h := f.rs.Holders[0].(*receiver.StageHolder)
	d := h.Checkpoint()
	raw, err := receiver.FetchManifest(ctx, h, d)
	if err != nil {
		t.Fatal(err)
	}
	m, err := record.DecodeClosureCheckpoint(raw)
	if err != nil {
		t.Fatal(err)
	}
	pieces, err := h.Fetch(ctx, receiver.StageRequest{Checkpoint: d, Part: receiver.PartChunk, Artifact: m.Baseline.Name, Count: 1})
	if err != nil || len(pieces) != 1 {
		t.Fatal(err)
	}
	b, err := baseline.Decode(m, pieces[0].Data)
	if err != nil || len(b.Ranges) == 0 {
		t.Fatal("need a separate claim artifact", err)
	}
	v := m.Volumes[0]
	return receiver.StageDirectory(m.Cluster, v.Volume, v.Generation, d), m.Baseline, b.Ranges[0].Artifact
}

// The last rename left complete bytes at the final name. Seeing those
// bytes again does not prove that the name is durable.
func TestReviewClaimRetryNeedsChunkDirectorySync(t *testing.T) {
	for _, which := range []string{"image", "claims"} {
		t.Run(which, func(t *testing.T) {
			f := reviewRoomSetup(t, 5981)
			ctx := t.Context()
			dir, image, claim := reviewClaimInfo(t, f)
			ref := image
			if which == "claims" {
				ref = claim
			}
			calls := 0
			fail := func(op string) error {
				if op == "syncdir "+path.Join(dir, ref.Name) && exists(f.own, path.Join(dir, ref.Name, "00000000000000000000.chunk")) {
					calls++
					return errInjected
				}
				return nil
			}
			f.own.step.Store(&fail)
			f.own.inTrim.Store(true)
			for attempt := 1; attempt <= 2; attempt++ {
				phase, err := f.r.StageResync(ctx, f.rs)
				if !errors.Is(err, errInjected) || calls != attempt || exists(f.own, dir+"/STAGED") {
					t.Fatalf("attempt %d, syncs %d, phase %v, STAGED %t, err %v", attempt, calls, phase, exists(f.own, dir+"/STAGED"), err)
				}
			}
			f.own.inTrim.Store(false)
			if phase, err := f.r.StageResync(ctx, f.rs); err != nil || phase != receiver.PhaseStaged {
				t.Fatalf("clean retry: %v, %v", phase, err)
			}
		})
	}
}

func TestReviewClaimBytesChargedBeforeIntent(t *testing.T) {
	f := reviewRoomSetup(t, 5982)
	dir, image, claim := reviewClaimInfo(t, f)
	before := diskFiles(t, f.own)
	var calls int
	f.rs.Room = func(_ context.Context, n uint64) error {
		calls++
		if n < 2*(image.Length+claim.Length)+64 {
			t.Fatalf("charged %d for image %d and claim %d before metadata", n, image.Length, claim.Length)
		}
		return ErrArchiveFull
	}
	_, err := f.r.AdvanceResync(t.Context(), f.rs)
	if !errors.Is(err, ErrArchiveFull) || calls != 1 || exists(f.own, dir+"/INTENT") || !maps.Equal(before, diskFiles(t, f.own)) {
		t.Fatalf("preflight changed disk or missed the refusal: %d calls, %v", calls, err)
	}
}
