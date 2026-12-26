package fsservice

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Roll three instances from an actual transaction. Frame seven is in
// the journal at the cut but still in the open instance of this copy.
func mixedArchivePrefix(t *testing.T) (TransactionRecovery, record.OriginStream) {
	t.Helper()
	in, v, h := archiveView(t)
	for _, s := range v.Streams {
		if len(s.Frames) < 7 {
			continue
		}
		s.Frames = s.Frames[:7]
		refs, data := mixedArchiveInstances(t, v, s, 2)
		if len(refs) != 3 || refs[2].Last != 6 {
			t.Fatalf("want three pairs of frames, got %+v", refs)
		}
		m := look5cCheckpoint(h.Baseline()).Manifest
		meta := closure.Meta{Checkpoint: m.Checkpoint, Baseline: m.Baseline, Catalog: m.Catalog, Payload: m.Payload, Ledgers: m.Ledgers, Archive: refs}
		cp, err := closure.CaptureMixed(v, meta, h.recovered.CheckpointFacts(v.Cut))
		if err != nil {
			t.Fatal(err)
		}
		in.Evidence.Checkpoint, in.Evidence.Archives = &cp, data
		return in, s.Stream
	}
	t.Fatal("no stream with seven frames")
	return in, record.OriginStream{}
}

func TestMixedCheckpointArchiveThrough(t *testing.T) {
	in, stream := mixedArchivePrefix(t)
	for _, through := range []uint64{2, 4, 6} {
		in.Evidence.ArchiveThrough = map[record.OriginStream]uint64{stream: through}
		if _, err := RecoverTransactions(t.Context(), in); err != nil {
			t.Fatalf("through %d: %v", through, err)
		}
	}
	other := stream
	other.Journal[0] ^= 1
	for name, request := range map[string]map[record.OriginStream]uint64{
		"empty": {}, "zero": {stream: 0}, "inside instance": {stream: 3},
		"open tail": {stream: 7}, "past cut": {stream: ^uint64(0)},
		"other journal": {stream: 6, other: 2},
	} {
		t.Run(name, func(t *testing.T) {
			trial := in
			trial.Evidence.ArchiveThrough = request
			requireArchiveRefusal(t, trial)
		})
	}
	in.Evidence.Archives = nil
	t.Run("metadata only", func(t *testing.T) { requireArchiveRefusal(t, in) })
	in.Evidence.Checkpoint = nil
	t.Run("no checkpoint", func(t *testing.T) { requireArchiveRefusal(t, in) })
}

func requireArchiveRefusal(t *testing.T, in TransactionRecovery) {
	t.Helper()
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("archive coverage mismatch: %v", err)
	}
}

func TestMixedCheckpointArchiveThroughGap(t *testing.T) {
	in, stream := mixedArchivePrefix(t)
	for i, name := range []string{"first", "middle", "last"} {
		t.Run(name, func(t *testing.T) {
			trial := in
			cp := *in.Evidence.Checkpoint
			refs := slices.Clone(cp.Manifest.Archive)
			trial.Evidence.Archives = maps.Clone(in.Evidence.Archives)
			delete(trial.Evidence.Archives, refs[i].Artifact)
			cp.Manifest.Archive = slices.Delete(refs, i, i+1)
			trial.Evidence.Checkpoint = &cp
			if _, err := RecoverTransactions(t.Context(), trial); err != nil {
				t.Fatalf("no coverage requested: %v", err)
			}
			if i > 0 {
				trial.Evidence.ArchiveThrough = map[record.OriginStream]uint64{stream: 2}
				if _, err := RecoverTransactions(t.Context(), trial); err != nil {
					t.Fatalf("gap beyond the prefix: %v", err)
				}
			}
			trial.Evidence.ArchiveThrough = map[record.OriginStream]uint64{stream: 6}
			requireArchiveRefusal(t, trial)
		})
	}
}
