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

// Make a newer root with the same bytes. Only the superseded stage is
// eligible for retirement, even though its chunks have identical names.
func reviewClaimSupersede(t *testing.T, f roomCheckFixture) {
	t.Helper()
	ctx := t.Context()
	if _, err := f.r.AdvanceResync(ctx, f.rs); err != nil {
		t.Fatal(err)
	}
	_, m, ok, err := receiver.InstalledManifest(ctx, f.own, *f.b.authority)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	root := path.Dir(f.root)
	files := diskFiles(t, f.own)
	arts := make(map[string][]byte)
	for name, data := range files {
		if path.Dir(name) == root {
			arts[path.Base(name)] = []byte(data)
		}
	}
	m.Checkpoint[1] ^= 1
	raw, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	h, err := receiver.NewStageHolder(raw, arts)
	if err != nil {
		t.Fatal(err)
	}
	p := successorPolicyForClaimTest(t, f.rs.Policy, h.Checkpoint())
	rs := receiver.Resync{Policy: p, Holders: []receiver.StageSource{h}}
	if _, err := f.r.AdvanceResync(ctx, rs); err != nil {
		t.Fatal(err)
	}
}

func TestReviewClaimRetireKeepsUnverifiableStage(t *testing.T) {
	ctx := t.Context()
	f := reviewRoomSetup(t, 5983)
	dir, image, claim := reviewClaimInfo(t, f)
	reviewClaimSupersede(t, f)
	for _, n := range []string{image.Name + "/00000000000000000000.chunk", claim.Name + ".chunks"} {
		original := path.Join(dir, n)
		aside := path.Join(path.Dir(dir), "saved")
		if err := f.own.Rename(ctx, original, aside); err != nil {
			t.Fatal(err)
		}
		before := diskFiles(t, f.own)
		stats, err := f.r.RetireResync(ctx)
		if err != nil || len(stats.Kept) != 1 || stats.Stages != 0 || !errors.Is(stats.Kept[0].Reason, receiver.ErrStagingBlocked) || !maps.Equal(before, diskFiles(t, f.own)) {
			t.Fatalf("unverifiable %s: retirement %+v, %v", n, stats, err)
		}
		if err := f.own.Rename(ctx, aside, original); err != nil {
			t.Fatal(err)
		}
	}
	fail := func(op string) error {
		if op == "unlink "+path.Join(dir, claim.Name+".chunks") {
			return errInjected
		}
		return nil
	}
	f.own.step.Store(&fail)
	f.own.inTrim.Store(true)
	_, err := f.r.RetireResync(ctx)
	if !errors.Is(err, errInjected) || !exists(f.own, path.Join(dir, image.Name, "00000000000000000000.chunk")) {
		t.Fatalf("lost baseline before retiring claims or missing refusal: %v", err)
	}
	f.own.inTrim.Store(false)
	stats, err := f.r.RetireResync(ctx)
	if err != nil || stats.Stages != 1 || len(stats.Kept) != 0 {
		t.Fatalf("retry: %+v, %v", stats, err)
	}
}

// A durable STAGED does not bypass the last check before installing
// reused chunks. A read-only phase inquiry does not pay that sync.
func TestConfirmClaimStageRetryWithoutHolder(t *testing.T) {
	f := reviewRoomSetup(t, 5984)
	ctx := t.Context()
	dir, _, claim := reviewClaimInfo(t, f)
	if phase, err := f.r.StageResync(ctx, f.rs); err != nil || phase != receiver.PhaseStaged {
		t.Fatalf("initial staging: %v, %v", phase, err)
	}
	f.rs.Holders = nil
	var calls int
	block := true
	check := func(op string) error {
		if op == "syncdir "+path.Join(dir, claim.Name) {
			calls++
			if block {
				return errInjected
			}
		}
		return nil
	}
	f.own.step.Store(&check)
	f.own.inTrim.Store(true)
	defer f.own.inTrim.Store(false)
	if phase, err := f.r.ResyncPhase(ctx, f.rs, nil); err != nil || phase != receiver.PhaseStaged || calls != 0 {
		t.Fatalf("inquiry: %v, %v, %d syncs", phase, err, calls)
	}
	if _, err := f.r.AdvanceResync(ctx, f.rs); !errors.Is(err, errInjected) || calls == 0 || exists(f.own, f.pointer) || exists(f.own, f.root) {
		t.Fatalf("install with sync refused: %v, %d syncs", err, calls)
	}
	calls = 0
	block = false
	if _, err := f.r.AdvanceResync(ctx, f.rs); err != nil || calls == 0 || !exists(f.own, f.pointer) {
		t.Fatalf("retry without holder: %v, %d syncs", err, calls)
	}
}
