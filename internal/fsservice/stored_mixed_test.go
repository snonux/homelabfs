package fsservice

import (
	"errors"
	"maps"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Discard the in-memory checkpoint and archive map. The original
// witnesses, first baseline and both journal suffixes stay mandatory.
func TestStoredMixedRecovery(t *testing.T) {
	in, indexes := archivedOrigins(t)
	ctx := t.Context()
	full, err := RecoverTransactions(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	cp := *in.Evidence.Checkpoint
	raw, err := record.EncodeMixedClosureCheckpoint(cp)
	if err != nil {
		t.Fatal(err)
	}
	ref := closurestore.Reference(raw)
	d, err := record.MixedClosureCheckpointDigest(cp)
	if err != nil {
		t.Fatal(err)
	}
	all := maps.Clone(in.Evidence.Archives)
	all[ref] = raw
	store := recoveryArchives(t, cp, all)
	in.Evidence.Archives, in.Evidence.Checkpoint = nil, nil
	in.Evidence.ReplayArchive = true
	for _, i := range indexes {
		j := &in.Evidence.Journals[i]
		j.Frames = j.Frames[1:]
	}
	in.Evidence.Checkpoint, err = store.ReadMixedCheckpoint(ctx, ref, d)
	if err != nil {
		t.Fatal(err)
	}
	got, err := RecoverArchivedTransactions(ctx, in, store)
	if err != nil {
		t.Fatal(err)
	}
	if got.Baseline() != full.Baseline() || !reflect.DeepEqual(got.images, full.images) ||
		!reflect.DeepEqual(got.recovered.Effects(), full.recovered.Effects()) {
		t.Fatal("staged mixed replay diverged from full journals")
	}
	if _, present, err := store.Current(); err != nil || present {
		t.Fatalf("unexpected publication: %v", err)
	}
}

func TestStoredMixedIdentity(t *testing.T) {
	in, _ := archivedOrigins(t)
	cp := *in.Evidence.Checkpoint
	raw, err := record.EncodeMixedClosureCheckpoint(cp)
	if err != nil {
		t.Fatal(err)
	}
	d, err := record.MixedClosureCheckpointDigest(cp)
	if err != nil {
		t.Fatal(err)
	}
	old, err := record.EncodeClosureCheckpoint(cp.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	ref, legacy := closurestore.Reference(raw), closurestore.Reference(old)
	truncated := closurestore.Reference(raw[:len(raw)-1])
	store := recoveryArchives(t, cp, map[record.ArtifactRef][]byte{ref: raw, legacy: old, truncated: raw[:len(raw)-1]})
	refuse := func(r record.ArtifactRef, digest record.Hash, want error) {
		t.Helper()
		if got, err := store.ReadMixedCheckpoint(t.Context(), r, digest); got != nil || !errors.Is(err, want) {
			t.Fatalf("want %v, got %v", want, err)
		}
	}
	refuse(ref, ref.SHA256, closurestore.ErrCorrupt)
	refuse(ref, record.Hash{}, closurestore.ErrRefused)
	refuse(legacy, d, closurestore.ErrRefused)
	refuse(truncated, d, closurestore.ErrCorrupt)
	other := ref
	other.ChunkRoot[0] ^= 1
	refuse(other, d, closurestore.ErrCorrupt)
	other = ref
	other.Length = record.MaxFrame + 1
	refuse(other, d, closurestore.ErrRefused)
}
