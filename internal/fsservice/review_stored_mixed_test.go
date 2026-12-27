package fsservice

import (
	"crypto/sha256"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// Compute D directly from the staged bytes, excluding the 24-byte
// HFSNOBJ header and four-byte checksum. Put it beside the archives.
func reviewStageMixed(t *testing.T, data map[record.ArtifactRef][]byte, cp record.MixedClosureCheckpoint) (record.ArtifactRef, record.Hash) {
	t.Helper()
	raw, err := record.EncodeMixedClosureCheckpoint(cp)
	if err != nil {
		t.Fatal(err)
	}
	ref := closurestore.Reference(raw)
	data[ref] = raw
	return ref, sha256.Sum256(raw[24 : len(raw)-4])
}

func TestReviewStoredMixedScope(t *testing.T) {
	in, _ := archivedOrigins(t)
	cp, data := *in.Evidence.Checkpoint, in.Evidence.Archives
	ref, d := reviewStageMixed(t, data, cp)
	foreign := cp
	foreign.Manifest.Cluster[0] ^= 0x80
	cluster, dc := reviewStageMixed(t, data, foreign)
	foreign = cp
	foreign.Manifest.Closure[0] ^= 0x80
	closure, dl := reviewStageMixed(t, data, foreign)
	legacy, err := record.EncodeClosureCheckpoint(cp.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	older := closurestore.Reference(legacy)
	data[older] = legacy
	s, disk := reviewArchiveStore(t, in, false)
	check := func(r record.ArtifactRef, digest record.Hash, want error) {
		t.Helper()
		if got, err := s.ReadMixedCheckpoint(t.Context(), r, digest); got != nil || !errors.Is(err, want) {
			t.Fatalf("wanted %v, got %v", want, err)
		}
	}
	check(cluster, dc, closurestore.ErrCorrupt)
	check(closure, dl, closurestore.ErrCorrupt)
	check(older, sha256.Sum256(legacy[24:len(legacy)-4]), closurestore.ErrRefused)
	renamed := ref
	renamed.Name = closure.Name
	check(renamed, d, closurestore.ErrCorrupt)
	for _, name := range disk.opened {
		if !strings.Contains(name, "/artifact-") {
			t.Fatalf("unexpected read on refusal %s", name)
		}
	}
	healing, hd := reviewArchiveStore(t, in, true)
	if got, err := healing.ReadMixedCheckpoint(t.Context(), ref, d); got != nil || !errors.Is(err, closurestore.ErrRefused) || len(hd.opened) != 0 {
		t.Fatalf("healing store read: %v, opens %v", err, hd.opened)
	}
}

// Two equal-size staged objects have the same closure, cut and archive
// list. One describes different transaction history. A matching D proves
// identity, while the independent witnesses still decide recovery.
func TestReviewStoredMixedReplay(t *testing.T) {
	in, indexes := archivedOrigins(t)
	cp := *in.Evidence.Checkpoint
	ref, d := reviewStageMixed(t, in.Evidence.Archives, cp)
	cp.Mixed.History[0] ^= 1
	other, second := reviewStageMixed(t, in.Evidence.Archives, cp)
	s, disk := reviewArchiveStore(t, in, false)
	if got, err := s.ReadMixedCheckpoint(t.Context(), other, d); got != nil || !errors.Is(err, closurestore.ErrCorrupt) {
		t.Fatalf("crossed digest: %v", err)
	}
	in.Evidence.Archives, in.Evidence.ReplayArchive = nil, true
	for _, i := range indexes {
		j := &in.Evidence.Journals[i]
		j.Frames = j.Frames[1:]
	}
	read := func(r record.ArtifactRef, digest record.Hash) *record.MixedClosureCheckpoint {
		t.Helper()
		got, err := s.ReadMixedCheckpoint(t.Context(), r, digest)
		if err != nil || got == nil {
			t.Fatalf("staged object: %v", err)
		}
		return got
	}
	in.Evidence.Checkpoint = read(other, second)
	if h, err := RecoverArchivedTransactions(t.Context(), in, s); h != nil ||
		!errors.Is(err, fsapi.Stale) || !errors.Is(err, origintxn.ErrContradiction) {
		t.Fatalf("changed history: %v", err)
	}
	in.Evidence.Checkpoint = read(ref, d)
	if h, err := RecoverArchivedTransactions(t.Context(), in, s); h == nil || err != nil {
		t.Fatalf("original checkpoint: %v", err)
	}
	for _, name := range disk.opened {
		if !strings.Contains(name, "/artifact-") {
			t.Fatalf("unexpected file access %s", name)
		}
	}
	if _, current, err := s.Current(); current || err != nil {
		t.Fatalf("unexpected publication: %v", err)
	}
}
